# Mitsubishi Electric ECHONET Lite for Home Assistant

Control Mitsubishi Electric air conditioners locally through MQTT. This add-on uses the [Go SDK](https://github.com/jpillora/mitsubishi-aircon-go-sdk) and has been designed for MAC-568IF-E Wi-Fi adapters. It publishes a climate entity plus the available airflow controls, room and outdoor temperatures, and cumulative energy for each configured unit. The energy value is the adapter's own counter in Wh. On multi-split systems, several indoor units may report the same or overlapping system consumption.

## Install

1. Install and start the Mosquitto broker, and enable discovery in Home Assistant's MQTT integration.
2. In **Settings → Apps → App store → Repositories**, add `https://github.com/jpillora/mitsubishi-aircon-homeassistant-addon` and install **Mitsubishi Electric ECHONET Lite**. Supervisor builds the add-on for aarch64 or amd64.
3. Set one entry for each adapter under **Configuration**. Give each unit a stable `id` and reserve its IPv4 address on your router.
4. Start the add-on. Its log shows when MQTT discovery has published the entities. Turn on **Start on boot** to resume polling after a host restart.

```yaml
poll_interval: 30
discovery_prefix: homeassistant
devices:
  - id: living
    name: Aircon Living
    address: 192.168.1.50
    instance: 1
    model: MAC-568IF-E
    entity_ids: {}
```

The instance defaults to 1 and the model label defaults to MAC-568IF-E. The add-on gets its broker credentials from Supervisor. Set `discovery_prefix` to match the HA MQTT integration if it uses an alternate prefix. The add-on listens on host UDP 3610 because the adapter addresses replies to that port.

## Fan strength

Use the **Fan strength** slider on each device. Set `0%` for Auto or `1–100%` for manual fan strength. The adapter has eight manual speeds, and the slider shows the nearest speed the adapter actually selected. Setting fan strength leaves the current HVAC mode unchanged.

Version 0.2.0 replaces the fan-speed dropdown with a `number` entity such as `number.aircon_living_fan_strength`. Use `number.set_value` to set it in automations. Existing `fan` entity ID overrides can stay in the configuration during upgrades. Use `fan_strength` for a custom number entity ID.

## Migrate from the ECHONET Lite integration

Disable the existing ECHONET Lite integration and restart Home Assistant Core if it still owns UDP 3610. MQTT creates new device registry entries. Change automations that target an old device ID to target the replacement entity or device.

The default climate entity ID for the example is `climate.aircon_living`. To request custom entity IDs at first discovery, add overrides under `entity_ids` after freeing those IDs in Home Assistant. Supported keys are `climate`, `room_temperature`, `outdoor_temperature`, `energy_wh`, `fan_strength`, `air_direction`, `swing`, `vertical` and `horizontal`. Home Assistant uses its entity registry assignment for entities already discovered.

## Development

```sh
cd mitsubishi_aircon
go test -race ./...
go vet ./...
docker build .
```
