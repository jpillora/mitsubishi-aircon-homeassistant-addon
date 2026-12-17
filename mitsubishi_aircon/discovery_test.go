package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jpillora/mitsubishi-aircon-go-sdk/pkg/aircon"
)

func TestDiscoveryForMAC568IFE(t *testing.T) {
	d := &unit{
		ID: "kitchen", Name: "Aircon Kitchen", Model: "MAC-568IF-E",
		EntityIDs: map[string]string{"energy_wh": "sensor.measured_cumulative_power_consumption_3"},
		readable:  []byte{aircon.Power, aircon.Mode, aircon.Setpoint, aircon.RoomTemp, aircon.OutdoorTemp, aircon.Energy, aircon.Fan, aircon.AirDirection, aircon.Swing, aircon.Vertical, aircon.Horizontal},
		writable:  []byte{aircon.Power, aircon.Mode, aircon.Setpoint, aircon.Fan, aircon.AirDirection, aircon.Swing, aircon.Vertical, aircon.Horizontal},
	}
	configs := d.discovery("homeassistant")
	if len(configs) != 9 {
		t.Fatalf("got %d entities, want 9", len(configs))
	}
	climate := configs["homeassistant/climate/mitsubishi_aircon_kitchen/climate/config"]
	if climate["default_entity_id"] != "climate.aircon_kitchen" ||
		climate["temperature_command_topic"] != "mitsubishi-aircon/kitchen/set/temperature" ||
		climate["current_temperature_topic"] != "mitsubishi-aircon/kitchen/state" || climate["fan_modes"] != nil {
		t.Fatalf("bad climate discovery: %v", climate)
	}
	fan := configs["homeassistant/number/mitsubishi_aircon_kitchen/fan_strength/config"]
	if fan["default_entity_id"] != "number.aircon_kitchen_fan_strength" || fan["mode"] != "slider" ||
		fan["command_topic"] != "mitsubishi-aircon/kitchen/set/fan_strength" || fan["min"] != 0 || fan["max"] != 100 ||
		configs["homeassistant/select/mitsubishi_aircon_kitchen/fan/config"] != nil {
		t.Fatalf("bad fan strength discovery: %v", fan)
	}
	energy := configs["homeassistant/sensor/mitsubishi_aircon_kitchen/energy_wh/config"]
	if energy["default_entity_id"] != "sensor.measured_cumulative_power_consumption_3" ||
		energy["state_class"] != "total_increasing" || energy["unit_of_measurement"] != "Wh" {
		t.Fatalf("bad energy discovery: %v", energy)
	}
	state := statePayload(aircon.State{Settings: map[byte]string{aircon.Vertical: "central", aircon.AirDirection: "auto-vert", aircon.Fan: "medium"}})
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if result["climate_swing"] != "auto-vert" || result["energy_wh"] != nil || result["fan_strength"] != float64(50) {
		t.Fatalf("bad state payload: %s", data)
	}
}

func TestOptionsAcceptLegacyFanOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "options.json")
	data := []byte(`{"devices":[{"id":"living","name":"Living","address":"192.168.1.50","entity_ids":{"fan":"select.aircon_living_air_flow_rate_setting","fan_strength":"number.living_fan"}}]}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	config, err := readOptions(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Devices[0].entityID("fan_strength"); got != "number.living_fan" {
		t.Fatalf("fan strength entity ID = %s", got)
	}
}

func TestOptionsRejectDuplicateEntityID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "options.json")
	data := []byte(`{"devices":[{"id":"living","name":"Living","address":"192.168.1.50"},{"id":"kitchen","name":"Kitchen","address":"192.168.1.51","entity_ids":{"climate":"climate.aircon_living"}}]}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readOptions(path); err == nil {
		t.Fatal("accepted colliding default and configured entity IDs")
	}
}
