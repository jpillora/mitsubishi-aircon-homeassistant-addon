package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type mqttService struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	SSL      bool   `json:"ssl"`
}

func supervisorMQTT(ctx context.Context, token string) (mqttService, error) {
	if token == "" {
		return mqttService{}, errors.New("missing Supervisor token")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://supervisor/services/mqtt", nil)
	if err != nil {
		return mqttService{}, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return mqttService{}, fmt.Errorf("get Supervisor MQTT service: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return mqttService{}, fmt.Errorf("Supervisor MQTT service returned HTTP %d", response.StatusCode)
	}
	var envelope struct {
		Result string      `json:"result"`
		Data   mqttService `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&envelope); err != nil {
		return mqttService{}, fmt.Errorf("decode Supervisor MQTT service: %w", err)
	}
	if envelope.Result != "ok" || envelope.Data.Host == "" || envelope.Data.Port < 1 || envelope.Data.Port > 65535 {
		return mqttService{}, errors.New("the Supervisor MQTT service is unavailable")
	}
	return envelope.Data, nil
}

type mqttBridge struct {
	client     mqtt.Client
	connected  chan struct{}
	birth      chan struct{}
	commands   chan command
	generation atomic.Uint64
	sessionID  uint64
	path       string
	known      map[string][]string
	discovered map[string]bool
}

func connect(ctx context.Context, broker mqttService, path string) (*mqttBridge, error) {
	b := &mqttBridge{
		connected: make(chan struct{}, 1), birth: make(chan struct{}, 1), commands: make(chan command, 64),
		path: path, known: make(map[string][]string),
	}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &b.known); err != nil || b.known == nil {
			return nil, errors.New("invalid persisted MQTT discovery index")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read MQTT discovery index: %w", err)
	}
	scheme := "tcp"
	if broker.SSL {
		scheme = "tls"
	}
	options := mqtt.NewClientOptions().
		AddBroker(scheme+"://"+net.JoinHostPort(broker.Host, strconv.Itoa(broker.Port))).
		SetClientID(topicPrefix).
		SetUsername(broker.Username).
		SetPassword(broker.Password).
		SetTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12}).
		SetConnectTimeout(10*time.Second).
		SetWriteTimeout(5*time.Second).
		SetConnectRetry(true).
		SetAutoReconnect(true).
		SetWill(bridgeStatus, "offline", 1, true).
		SetOnConnectHandler(func(mqtt.Client) {
			b.generation.Add(1)
			select {
			case b.connected <- struct{}{}:
			default:
			}
		})
	b.client = mqtt.NewClient(options)
	if err := mqttWait(ctx, b.client.Connect()); err != nil {
		b.client.Disconnect(0)
		return nil, fmt.Errorf("connect to MQTT: %w", err)
	}
	return b, nil
}

func (b *mqttBridge) ready() bool {
	return b.sessionID != 0 && b.sessionID == b.generation.Load() && b.client.IsConnectionOpen()
}

func (b *mqttBridge) session(ctx context.Context, prefix string, devices map[string]*unit) error {
	if !b.client.IsConnectionOpen() {
		return errors.New("disconnected from MQTT")
	}
	session := b.generation.Load()
	b.sessionID = 0
	if err := b.publish(ctx, bridgeStatus, "offline"); err != nil {
		return err
	}
	if err := mqttWait(ctx, b.client.Subscribe(topicPrefix+"/+/set/+", 1, b.onCommand)); err != nil {
		return err
	}
	if err := mqttWait(ctx, b.client.Subscribe(prefix+"/status", 1, b.onBirth)); err != nil {
		return err
	}
	for id, topics := range b.known {
		if _, exists := devices[id]; exists {
			continue
		}
		for _, topic := range topics {
			if err := b.publish(ctx, topic, []byte{}); err != nil {
				return err
			}
		}
		for _, suffix := range []string{"/state", "/status"} {
			if err := b.publish(ctx, topicPrefix+"/"+id+suffix, []byte{}); err != nil {
				return err
			}
		}
		if err := b.saveTopics(id, nil); err != nil {
			return err
		}
	}
	for _, d := range devices {
		if err := b.publish(ctx, d.base()+"/status", "offline"); err != nil {
			return err
		}
	}
	if err := b.publish(ctx, bridgeStatus, "online"); err != nil {
		return err
	}
	b.discovered = make(map[string]bool)
	b.sessionID = session
	return nil
}

func (b *mqttBridge) onCommand(_ mqtt.Client, message mqtt.Message) {
	if message.Retained() || len(message.Payload()) > 64 {
		return
	}
	parts := strings.Split(message.Topic(), "/")
	if len(parts) != 4 || parts[0] != topicPrefix || parts[2] != "set" {
		return
	}
	select {
	case b.commands <- command{parts[1], parts[3], string(message.Payload())}:
	default:
		log.Print("MQTT command queue is full")
	}
}

func (b *mqttBridge) onBirth(_ mqtt.Client, message mqtt.Message) {
	if message.Retained() || string(message.Payload()) != "online" {
		return
	}
	select {
	case b.birth <- struct{}{}:
	default:
	}
}

func (b *mqttBridge) discover(ctx context.Context, d *unit, prefix string) error {
	if b.discovered[d.ID] {
		return nil
	}
	configs := d.discovery(prefix)
	topics := make([]string, 0, len(configs))
	for topic := range configs {
		topics = append(topics, topic)
	}
	slices.Sort(topics)
	previous := b.known[d.ID]
	// Save the union before publishing so an interrupted update can be cleaned up.
	pending := slices.Concat(previous, topics)
	slices.Sort(pending)
	if err := b.saveTopics(d.ID, slices.Compact(pending)); err != nil {
		return err
	}
	for _, topic := range previous {
		if _, valid := configs[topic]; !valid {
			if err := b.publish(ctx, topic, []byte{}); err != nil {
				return err
			}
		}
	}
	for _, topic := range topics {
		if err := b.publish(ctx, topic, configs[topic]); err != nil {
			return err
		}
	}
	if err := b.saveTopics(d.ID, topics); err != nil {
		return err
	}
	b.discovered[d.ID] = true
	log.Printf("%s: published %d MQTT entities", d.Name, len(topics))
	return nil
}

func (b *mqttBridge) saveTopics(id string, topics []string) error {
	current := b.known[id]
	if slices.Equal(current, topics) {
		return nil
	}
	if len(topics) == 0 {
		delete(b.known, id)
	} else {
		b.known[id] = topics
	}
	if err := writeIndex(b.path, b.known); err != nil {
		if current == nil {
			delete(b.known, id)
		} else {
			b.known[id] = current
		}
		return err
	}
	return nil
}

func writeIndex(path string, index map[string][]string) error {
	file, err := os.CreateTemp(filepath.Dir(path), "discovery-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := errors.Join(json.NewEncoder(file).Encode(index), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (b *mqttBridge) publish(ctx context.Context, topic string, value any) error {
	if !b.client.IsConnectionOpen() {
		return errors.New("disconnected from MQTT")
	}
	var payload []byte
	switch v := value.(type) {
	case []byte:
		payload = v
	case string:
		payload = []byte(v)
	default:
		var err error
		payload, err = json.Marshal(value)
		if err != nil {
			return err
		}
	}
	if err := mqttWait(ctx, b.client.Publish(topic, 1, true, payload)); err != nil {
		return fmt.Errorf("publish %s: %w", topic, err)
	}
	return nil
}

func (b *mqttBridge) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = b.publish(ctx, bridgeStatus, "offline")
	b.client.Disconnect(250)
}

func mqttWait(ctx context.Context, token mqtt.Token) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-token.Done():
		return token.Error()
	}
}
