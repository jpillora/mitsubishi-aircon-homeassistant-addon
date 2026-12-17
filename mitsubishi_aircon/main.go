package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jpillora/mitsubishi-aircon-go-sdk/pkg/aircon"
)

var version = "dev"

type command struct {
	id, control, value string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	config, err := readOptions("/data/options.json")
	if err != nil {
		return err
	}
	client, err := aircon.Listen(netip.MustParseAddrPort("0.0.0.0:3610"))
	if err != nil {
		return err
	}
	defer client.Close()
	broker, err := supervisorMQTT(ctx, os.Getenv("SUPERVISOR_TOKEN"))
	if err != nil {
		return err
	}
	bridge, err := connect(ctx, broker, "/data/discovery.json")
	if err != nil {
		return err
	}
	defer bridge.close()

	devices := make(map[string]*unit, len(config.Devices))
	for _, d := range config.Devices {
		devices[d.ID] = d
	}
	interval := time.Duration(config.PollInterval) * time.Second
	log.Printf("Mitsubishi Electric ECHONET Lite %s: polling %d units every %s", version, len(devices), interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	poll := func() {
		for _, d := range config.Devices {
			if ctx.Err() == nil {
				report(ctx, client, bridge, d, config.DiscoveryPrefix)
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-bridge.connected:
			if err := bridge.session(ctx, config.DiscoveryPrefix, devices); err != nil {
				log.Printf("MQTT setup: %v", err)
				// A failed subscribe or cleanup is retried on the next tick or reconnect.
				continue
			}
			poll()
		case <-ticker.C:
			if !bridge.ready() {
				if err := bridge.session(ctx, config.DiscoveryPrefix, devices); err != nil {
					log.Printf("MQTT setup: %v", err)
					continue
				}
			}
			poll()
		case <-bridge.birth:
			if bridge.ready() {
				poll()
			}
		case cmd := <-bridge.commands:
			d := devices[cmd.id]
			if !bridge.ready() || d == nil || d.writable == nil {
				continue
			}
			if err := apply(ctx, client, d, cmd); err != nil {
				log.Printf("%s: %s command: %v", d.Name, cmd.control, err)
			}
			report(ctx, client, bridge, d, config.DiscoveryPrefix)
		}
	}
}

func report(ctx context.Context, client *aircon.Client, bridge *mqttBridge, d *unit, prefix string) {
	if err := update(ctx, client, bridge, d, prefix); err != nil && ctx.Err() == nil {
		log.Printf("%s: %v", d.Name, err)
		if err := bridge.publish(ctx, d.base()+"/status", "offline"); err != nil {
			log.Printf("%s: publish unavailable: %v", d.Name, err)
		}
	}
}

func update(ctx context.Context, client *aircon.Client, bridge *mqttBridge, d *unit, prefix string) error {
	if d.readable == nil {
		readable, writable, err := client.PropertyMaps(ctx, d.device)
		if err != nil {
			return err
		}
		d.readable, d.writable = readable, writable
	}
	state, err := client.ReadState(ctx, d.device, d.readable)
	if err != nil {
		return err
	}
	if err := bridge.discover(ctx, d, prefix); err != nil {
		return err
	}
	if err := bridge.publish(ctx, d.base()+"/state", statePayload(state)); err != nil {
		return err
	}
	return bridge.publish(ctx, d.base()+"/status", "online")
}

func apply(ctx context.Context, client *aircon.Client, d *unit, cmd command) error {
	canWrite := func(epc byte) bool { return slices.Contains(d.writable, epc) }
	value := strings.TrimSpace(cmd.value)
	switch cmd.control {
	case "mode":
		if canWrite(aircon.Power) && canWrite(aircon.Mode) {
			return client.SetMode(ctx, d.device, value)
		}
	case "temperature":
		if canWrite(aircon.Setpoint) {
			degrees, err := strconv.ParseFloat(value, 64)
			if err != nil || degrees != math.Trunc(degrees) || degrees < aircon.MinSetpoint || degrees > aircon.MaxSetpoint {
				return errors.New("expected a whole Celsius setpoint between 15 and 35")
			}
			return client.SetTemperature(ctx, d.device, int(degrees))
		}
	case "fan_strength":
		if canWrite(aircon.Fan) {
			percent, err := strconv.ParseFloat(value, 64)
			if err != nil || percent != math.Trunc(percent) || percent < 0 || percent > 100 {
				return errors.New("expected a whole fan percentage between 0 and 100")
			}
			return client.SetFanPercentage(ctx, d.device, int(percent))
		}
	case "climate_swing":
		if canWrite(aircon.AirDirection) && canWrite(aircon.Vertical) {
			if value == "auto-vert" {
				return client.SetSetting(ctx, d.device, aircon.AirDirection, value)
			}
			if !slices.Contains(aircon.Choices(aircon.Vertical), value) {
				return errors.New("invalid vertical vane position")
			}
			if err := client.SetSetting(ctx, d.device, aircon.Vertical, value); err != nil {
				return err
			}
			return client.SetSetting(ctx, d.device, aircon.AirDirection, "non-auto")
		}
	default:
		for _, control := range controls {
			if control.key == cmd.control && canWrite(control.epc) {
				return client.SetSetting(ctx, d.device, control.epc, value)
			}
		}
	}
	return fmt.Errorf("unsupported control %q", cmd.control)
}
