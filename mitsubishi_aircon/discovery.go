package main

import (
	"fmt"
	"maps"
	"slices"

	"github.com/jpillora/mitsubishi-aircon-go-sdk/pkg/aircon"
)

const (
	topicPrefix  = "mitsubishi-aircon"
	bridgeStatus = topicPrefix + "/status"
	repository   = "https://github.com/jpillora/mitsubishi-aircon-homeassistant-addon"
)

type discoveryConfig map[string]any

type control struct {
	key  string
	name string
	epc  byte
}

var controls = []control{
	{"air_direction", "Automatic control of air flow direction setting", aircon.AirDirection},
	{"swing", "Automatic swing of air flow setting", aircon.Swing},
	{"vertical", "Air flow direction vertical setting", aircon.Vertical},
	{"horizontal", "Air flow direction horizontal setting", aircon.Horizontal},
}

var measurements = []struct {
	key, name, class, unit, kind string
	epc                          byte
}{
	{"room_temperature", "Room temperature", "temperature", "°C", "measurement", aircon.RoomTemp},
	{"outdoor_temperature", "Outdoor air temperature", "temperature", "°C", "measurement", aircon.OutdoorTemp},
	{"energy_wh", "Measured cumulative power consumption", "energy", "Wh", "total_increasing", aircon.Energy},
}

func (d *unit) base() string { return topicPrefix + "/" + d.ID }

func (d *unit) discovery(prefix string) map[string]discoveryConfig {
	configs := make(map[string]discoveryConfig)
	id := "mitsubishi_aircon_" + d.ID
	base := d.base()
	common := discoveryConfig{
		"qos": 1,
		"device": map[string]any{
			"identifiers": []string{id}, "name": d.Name, "manufacturer": "Mitsubishi Electric", "model": d.Model,
		},
		"origin":            map[string]string{"name": "Mitsubishi Electric ECHONET Lite", "sw_version": version, "support_url": repository},
		"availability_mode": "all",
		"availability": []map[string]string{
			{"topic": bridgeStatus}, {"topic": base + "/status"},
		},
	}

	entity := func(platform, key string, name any, fields discoveryConfig) {
		config := maps.Clone(common)
		maps.Copy(config, fields)
		config["name"] = name
		config["unique_id"] = id + "_" + key
		config["default_entity_id"] = d.entityID(key)
		configs[prefix+"/"+platform+"/"+id+"/"+key+"/config"] = config
	}

	stateTopic := base + "/state"
	canRead := func(epc byte) bool { return slices.Contains(d.readable, epc) }
	canWrite := func(epc byte) bool { return canRead(epc) && slices.Contains(d.writable, epc) }
	if canWrite(aircon.Power) && canWrite(aircon.Mode) {
		climate := discoveryConfig{
			"modes": aircon.Choices(aircon.Mode), "mode_command_topic": base + "/set/mode",
			"mode_state_topic": stateTopic, "mode_state_template": "{{ value_json.mode or 'off' }}",
			"action_topic": stateTopic, "action_template": "{{ value_json.action }}",
			"temperature_unit": "C", "min_temp": aircon.MinSetpoint, "max_temp": aircon.MaxSetpoint,
			"temp_step": 1, "precision": 1,
		}
		if canRead(aircon.RoomTemp) {
			climate["current_temperature_topic"] = stateTopic
			climate["current_temperature_template"] = "{{ value_json.room_temperature }}"
		}
		if canWrite(aircon.Setpoint) {
			climate["temperature_command_topic"] = base + "/set/temperature"
			climate["temperature_state_topic"] = stateTopic
			climate["temperature_state_template"] = "{{ value_json.setpoint }}"
		}
		if canWrite(aircon.Vertical) && canWrite(aircon.AirDirection) {
			climate["swing_modes"] = append([]string{"auto-vert"}, aircon.Choices(aircon.Vertical)...)
			climate["swing_mode_command_topic"] = base + "/set/climate_swing"
			climate["swing_mode_state_topic"] = stateTopic
			climate["swing_mode_state_template"] = "{{ value_json.climate_swing }}"
		}
		if canWrite(aircon.Horizontal) {
			climate["swing_horizontal_modes"] = aircon.Choices(aircon.Horizontal)
			climate["swing_horizontal_mode_command_topic"] = base + "/set/horizontal"
			climate["swing_horizontal_mode_state_topic"] = stateTopic
			climate["swing_horizontal_mode_state_template"] = settingTemplate(aircon.Horizontal)
		}
		entity("climate", "climate", nil, climate)
	}
	if canWrite(aircon.Fan) {
		entity("number", "fan_strength", "Fan strength", discoveryConfig{
			"min": 0, "max": 100, "step": 1, "mode": "slider", "unit_of_measurement": "%", "icon": "mdi:fan",
			"command_topic": base + "/set/fan_strength", "state_topic": stateTopic,
			"value_template": "{{ value_json.fan_strength }}",
		})
	}
	for _, metric := range measurements {
		if canRead(metric.epc) {
			entity("sensor", metric.key, metric.name, discoveryConfig{
				"device_class": metric.class, "unit_of_measurement": metric.unit, "state_class": metric.kind,
				"state_topic": stateTopic, "value_template": "{{ value_json." + metric.key + " }}",
			})
		}
	}
	for _, setting := range controls {
		if canWrite(setting.epc) {
			entity("select", setting.key, setting.name, discoveryConfig{
				"options": aircon.Choices(setting.epc), "command_topic": base + "/set/" + setting.key,
				"state_topic": stateTopic, "value_template": settingTemplate(setting.epc),
			})
		}
	}
	return configs
}

func settingTemplate(code byte) string {
	return fmt.Sprintf("{{ value_json.settings.get('%d') }}", code)
}

type climateState struct {
	aircon.State
	Action       string `json:"action"`
	ClimateSwing string `json:"climate_swing"`
	FanStrength  *int   `json:"fan_strength"`
}

func statePayload(state aircon.State) climateState {
	swing := state.Settings[aircon.Vertical]
	if slices.Contains([]string{"auto", "auto-vert"}, state.Settings[aircon.AirDirection]) {
		swing = "auto-vert"
	}
	payload := climateState{State: state, Action: climateAction(state), ClimateSwing: swing}
	if strength, valid := state.FanPercentage(); valid {
		payload.FanStrength = &strength
	}
	return payload
}

func climateAction(state aircon.State) string {
	switch state.Mode {
	case "heat":
		return "heating"
	case "cool":
		return "cooling"
	case "dry":
		return "drying"
	case "fan_only":
		return "fan"
	case "heat_cool":
		if state.RoomTemp != nil && state.Setpoint != nil {
			if *state.Setpoint < *state.RoomTemp {
				return "cooling"
			}
			if *state.Setpoint > *state.RoomTemp {
				return "heating"
			}
		}
		return "idle"
	default:
		return "off"
	}
}
