# ESPHome

Your ESPHome devices' sensors, binary sensors, switches, buttons and text sensors, live, through
the device's own native API (TCP 6053), encrypted with its API key. Switches can be turned on and
off and buttons pressed from here, on a device you allow it for. Nothing is flashed or installed on
the device, and Home Assistant is not needed.

This device now: :entity[status]

## Set it up

1. On this page's **Settings** tab, add one connection per device: its **Address** as an IP
   (`192.168.1.50`, with `:port` if its API is not on 6053), and its **API encryption key**. Save.
2. Leave **Allow switch and button calls** off to only read the device. Turn it on to control its
   switches and buttons from Hearth.
3. The device shows under **Devices → From plugins** within seconds, with its entities. Its states
   come in as the device sends them.

:::tip
The encryption key is the `api: encryption: key:` of the device's YAML, base64 of 32 bytes, such
as `px7tsbK3C7bpXHr2OevEV2ZMg/FrNBw2+O2pNPbedtA=`. The ESPHome dashboard shows it, and
`esphome config device.yaml` prints it. Hearth seals it on the hub; it never leaves the hub but
inside the device's Noise session, and changing the address clears it, so a key is never sent to
another host. A device without encryption takes no key; one on old firmware with an
`api: password:` takes that password instead, which crosses your network in the clear.
:::

Give the device a fixed IP (a DHCP reservation): Hearth reaches only the address you type, and a
host name is refused. Network discovery still finds ESPHome devices by their mDNS announcement
(`_esphomelib._tcp`) under **Network**, so you can see their IPs there.

## Commands

| Command | Class | What it does |
| --- | --- | --- |
| `status` | read | The device's state, entities, encryption and whether it takes calls |
| `entities` | read | Its entities and their states, as last sent |
| `info` | read | What the device says of itself (name, board, MAC, ESPHome version) |
| `call` | safe, web UI only | Turns a switch on or off, or presses a button (`{"entity": "switch.relay", "action": "on"}`) |

:command[Read the device now]{name=status}

:::warning
A switch or a button does whatever its firmware makes it do: a relay may run a heater or a pump.
A call works only on a device added with **Allow switch and button calls** on, only from the web
UI (never an automation or an MCP client), and your policy may hold it for approval. Each one is
audited.
:::

## How it works

```mermaid
flowchart LR
  hub[Hearth hub] -- address, sealed key --> esp[esphome.wasm]
  esp -- Noise over TCP 6053, a connection the hub holds --> dev[(Your ESPHome device)]
  dev -- entities and states, live --> esp
  esp -- device and entities --> hub
  hub -- call, decided and audited --> esp
```

Each device has one connection. When it drops (a reboot, Wi-Fi), the device shows offline and
the plugin connects again, waiting longer each time up to a minute. A wrong key or password shows
on the device as the reason, and is tried again only once a minute.

One plugin serves every device, in up to 128 MiB of memory, which it takes only as it needs it.
Measured against simulated devices: 32 MiB holds about 150 devices of a few entities each, 64 MiB
256 devices of 20 entities, and 128 MiB the hub's most, 256 devices of 62 entities each. When a
large fleet's devices and entities are more than one message to the hub takes (768 KiB), each
device shows the same smaller number of its entities on its device page; the **Entities** table
still lists them all. More:
[ESPHome](https://github.com/gvart/hearth/blob/main/docs/esphome.md) in the Hearth docs.
