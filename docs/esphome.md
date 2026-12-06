---
title: ESPHome
description: The official ESPHome plugin reads ESPHome devices through their native API, shows their sensors, binary sensors and switches live, and turns switches or presses buttons through policy.
---

The official **ESPHome** plugin reads the ESPHome devices you already run through their native API,
the one Home Assistant uses, on TCP port 6053. Nothing is flashed or installed: the device keeps its
firmware and its YAML, and Home Assistant can stay connected alongside Hearth. The plugin reads its
sensors, binary sensors, switches, buttons and text sensors, keeps their states live, and writes only
when you turn a switch or press a button on a device you added with calls allowed.

> **Not yet tested on a real device.** The plugin has been tested against a fake ESPHome device
> written from ESPHome's own frame helpers and `api.proto`. It has not been run against real firmware
> yet.

The plugin ships with each release, in its plugins archive, which hub installs and the Docker image
include: turning it on needs no download and works on a hub with no internet access (see
[Official plugins](plugins.md#official-plugins)). It replaced the hub's built-in ESPHome devices: a
hub that had some logs their names once when it upgrades. Add each again as an instance of the
plugin, with its key.

## Find the device

ESPHome devices with the native API announce `_esphomelib._tcp` over mDNS. A network scan (see
[Network discovery](discovery.md)) lists them under **On your network** as smart-home devices, with
their IP: that IP is the address to give the plugin. Once the plugin is installed, such a row shows
**Add to ESPHome**, which opens its form with the name and address filled in (see
[Adding a host to a plugin](discovery.md#adding-a-host-to-a-plugin)): add the key and save.

## Turn it on

1. In Hearth, open **Platforms → Connect platform** (or **Settings → Plugins → Browse**), pick
   **ESPHome** (Official) and turn it on. That installs it, the dangerous action
   `plugin.registry.install`, so it asks for your password again.
2. Add a device on its **Settings** tab, then save:

   | Field                          | What to give                                                                            |
   | ------------------------------ | --------------------------------------------------------------------------------------- |
   | Address                        | The device's IP, as `192.168.1.50`, with `:port` if it is not 6053. Host names, `.local` too, are refused. |
   | API encryption key             | `api: encryption: key:` from the device's YAML: base64 of 32 bytes.                     |
   | API password                   | Only for a device without encryption that has an `api: password:`. Leave it empty otherwise. |
   | Allow switch and button calls  | Off by default: Hearth only reads the device. See [Calls](#calls).                      |

   The form says **will reach 192.168.1.50:6053**: that host and port are the only ones the plugin
   may reach for this device. Saving is `plugin.instance.create`, with the password again.
3. Each device is one instance of the plugin: add another from the plugin's page for the next one.

```yaml
# The device's YAML
api:
  encryption:
    key: "px7tsbK3C7bpXHr2OevEV2ZMg/FrNBw2+O2pNPbedtA="
```

A device without `encryption:` speaks plaintext: leave the key empty. Firmware older than ESPHome
2026.1 may also have an API `password:`; give it as the password. Prefer a key: on plaintext the
states, and the password, cross the network in the clear. A key given to a plaintext device, or none
given to an encrypted one, shows as the device's error, and so does a key with a password.

The key and the password are instance secrets: sealed (AES-256-GCM, under a key derived from the hub
CA key) before they reach the database, and re-sealed when the hub CA is rotated. They are never
logged, served by the API or written to the audit log, and never shown again. Changing the address
clears them, so a key is never sent to a host it was not given for.

Give the device a fixed address (a DHCP reservation): the plugin connects to the IP it was given. A
device that moves shows as offline until you change its address.

From the CLI, `hearth plugin install esphome` turns it on; its devices are added in the UI or with
`POST /api/v1/plugins/esphome/instances` (see [Instances and secrets](plugins.md#instances-and-secrets)).

## What Hearth shows

Each device is a device under **Devices → From plugins**, with a `status` (connecting, online or
offline) and an `error` entity, then every entity the device does not disable by default, with its
state:

| Entity        | Id                       | State                                  |
| ------------- | ------------------------ | -------------------------------------- |
| Sensor        | `sensor.<object_id>`     | Its value, with its unit               |
| Binary sensor | `binary_sensor.<object_id>` | `true` or `false`                   |
| Switch        | `switch.<object_id>`     | `true` or `false`                      |
| Text sensor   | `text_sensor.<object_id>`| Its text                               |
| Button        | `button.<object_id>`     | None: it can only be pressed           |

The plugin subscribes to the device's states, so a change on the device reaches the hub at once; the
device's page reads them every 5 seconds, and the plugin page's **Entities** table every 30. The
plugin page also shows what the device says of itself: its name, board, manufacturer, MAC and ESPHome version.
A device reports at most 62 entities of its own; more are left out.

Every hub of a cluster runs the plugin, and so connects to every device itself: with three hubs, a
device has three Hearth connections, as well as Home Assistant's. An ESPHome device takes a handful of
API clients at once. A device that cannot be reached, or rejects the key, shows as offline with the
reason, and the plugin keeps trying: after a second, then twice as long each time up to a minute, and
once a minute after a rejected key. A device that stops answering its pings for a minute is offline until it answers
again.

## Calls

A device added with **Allow switch and button calls** offers **Turn on**, **Turn off** and **Press**
beside its switches and buttons, on the plugin's **Entities** table. Each one is the plugin command
`call`, decided by policy and audited before anything is sent to the device:

| Call                 | Command | Class | Sends                  |
| -------------------- | ------- | ----- | ---------------------- |
| Turn a switch on/off | `call`  | safe  | `SwitchCommandRequest` |
| Press a button       | `call`  | safe  | `ButtonCommandRequest` |

`call` takes `{"entity": "switch.relay", "action": "on"}`: `on` or `off` for a switch, `press` for a
button. It is audited as `plugin.command.safe` with the entity and the action. Only a signed-in admin
in the web UI may call: automations and MCP clients are refused before policy. A device added
read-only refuses every call. Adding and removing a device are `plugin.instance.create` and
`plugin.instance.remove`, dangerous, with the password again.

Hearth sends nothing else: no firmware updates, no YAML, no logs, no Home Assistant services.

## Protocol notes

The plugin speaks the native API itself, in Go compiled to WASM: frames of `0x00`, a varint length
and a varint message type for plaintext, or `0x01` and a 16-bit length for Noise
(`Noise_NNpsk0_25519_ChaChaPoly_SHA256` with the encryption key as the pre-shared key, using
[flynn/noise](https://github.com/flynn/noise)) inside its sandbox, over a TCP connection the hub
dials and holds for it. The messages it uses are a subset of ESPHome's `api.proto` (MIT licensed),
encoded by hand. It answers the device's pings and pings it in turn, so a device that lost power is
noticed within a minute. A frame over 64 KiB, or a device listing more than 256 entities, ends the
connection as a protocol error.
