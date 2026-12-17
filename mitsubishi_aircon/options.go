package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strings"

	"github.com/jpillora/mitsubishi-aircon-go-sdk/pkg/aircon"
)

type options struct {
	PollInterval    int     `json:"poll_interval"`
	DiscoveryPrefix string  `json:"discovery_prefix"`
	Devices         []*unit `json:"devices"`
}

type unit struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Address   string            `json:"address"`
	Instance  int               `json:"instance"`
	Model     string            `json:"model"`
	EntityIDs map[string]string `json:"entity_ids"`

	device   aircon.Device
	readable []byte
	writable []byte
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,47}$`)
var validObjectID = regexp.MustCompile(`^[a-z0-9][a-z0-9_]*$`)

var entityDomains = map[string]string{
	"climate": "climate", "room_temperature": "sensor", "outdoor_temperature": "sensor", "energy_wh": "sensor",
	"fan_strength": "number", "air_direction": "select", "swing": "select", "vertical": "select", "horizontal": "select",
}

func (d *unit) entityID(key string) string {
	if configured := d.EntityIDs[key]; configured != "" {
		return configured
	}
	id := entityDomains[key] + ".aircon_" + d.ID
	if key != "climate" {
		id += "_" + key
	}
	return id
}

func readOptions(path string) (options, error) {
	config := options{PollInterval: 30, DiscoveryPrefix: "homeassistant"}
	data, err := os.ReadFile(path)
	if err != nil {
		return config, fmt.Errorf("read add-on options: %w", err)
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return config, fmt.Errorf("decode add-on options: %w", err)
	}
	if config.PollInterval < 5 || config.PollInterval > 3600 {
		return config, errors.New("poll_interval must be between 5 and 3600 seconds")
	}
	if config.DiscoveryPrefix == "" || strings.ContainsAny(config.DiscoveryPrefix, "#+\x00") ||
		strings.HasPrefix(config.DiscoveryPrefix, "/") || strings.HasSuffix(config.DiscoveryPrefix, "/") {
		return config, errors.New("invalid MQTT discovery prefix")
	}
	if len(config.Devices) == 0 {
		return config, errors.New("configure at least one air conditioner in the add-on options")
	}
	ids, endpoints := make(map[string]bool), make(map[aircon.Device]bool)
	entityIDs := make(map[string]bool)
	for _, d := range config.Devices {
		if d == nil || !validID.MatchString(d.ID) || strings.TrimSpace(d.Name) == "" {
			return config, errors.New("each device requires a name and an ID made of lowercase letters, digits or underscores")
		}
		ip, err := netip.ParseAddr(d.Address)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() {
			return config, fmt.Errorf("device %s requires a unicast IPv4 address", d.ID)
		}
		if d.Instance == 0 {
			d.Instance = 1
		}
		if d.Instance < 1 || d.Instance > 127 {
			return config, fmt.Errorf("device %s instance must be between 1 and 127", d.ID)
		}
		if d.Model == "" {
			d.Model = "MAC-568IF-E"
		}
		for key, entityID := range d.EntityIDs {
			if key == "fan" {
				continue // Accept the old select override during upgrades.
			}
			domain, objectID, ok := strings.Cut(entityID, ".")
			if !ok || domain != entityDomains[key] || !validObjectID.MatchString(objectID) {
				return config, fmt.Errorf("device %s has an invalid %s entity ID", d.ID, key)
			}
		}
		for key := range entityDomains {
			entityID := d.entityID(key)
			if entityIDs[entityID] {
				return config, fmt.Errorf("device %s has a duplicate entity ID %s", d.ID, entityID)
			}
			entityIDs[entityID] = true
		}
		d.device = aircon.NewDevice(ip)
		d.device.Instance = byte(d.Instance)
		if ids[d.ID] || endpoints[d.device] {
			return config, fmt.Errorf("duplicate device ID or endpoint for %s", d.ID)
		}
		ids[d.ID], endpoints[d.device] = true, true
	}
	return config, nil
}
