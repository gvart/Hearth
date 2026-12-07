---
title: Getting started
description: Run a hub and bring your first device into it in about five minutes.
---

By the end of this page you have a Hearth hub running, your devices (a Raspberry Pi, a NAS, a mini
PC) showing up in its web UI, and, if you started on your laptop, two or more of those devices
running the hub in its place, so you can shut the laptop. You need:

- **a machine for the first hub**: Linux or macOS, amd64 or arm64. Your laptop is fine: the devices
  you add take over from it (step 7).
- **a device to add**: Linux (amd64, arm64, armv7) or macOS, on the same network, with `curl`.
- the hub's address as the device sees it: its LAN IP or a DNS name. Below it is `192.168.1.10`;
  use yours everywhere you see it. To find it: `ipconfig getifaddr en0` on macOS, `hostname -I` on
  Linux. The hub finds its LAN IP itself; you need it only to open the UI from another machine.

Hearth is pre-alpha: every release so far is a pre-release, `v0.0.1-rc.N`. The commands below use
`0.0.1-rc.15`; take the newest from the
[releases page](https://github.com/gvart/hearth/releases).

## 1. Download Hearth on the hub machine

Hub and agent are the same single binary. Pick the archive for the hub machine
(`darwin_arm64` for an Apple silicon Mac, `darwin_amd64`, `linux_amd64`, `linux_arm64` or
`linux_armv7`):

```sh
VERSION=0.0.1-rc.15
PLATFORM=darwin_arm64
curl -fsSLO "https://github.com/gvart/hearth/releases/download/v${VERSION}/hearth_${VERSION}_${PLATFORM}.tar.gz"
tar -xzf "hearth_${VERSION}_${PLATFORM}.tar.gz" hearth
# The official plugins (Pi-hole, Prometheus, Proxmox VE, OpenWrt, OPNsense, UniFi, Telegram...): kept next to hearth,
# the hub turns them on with no network. Same version as the binary.
curl -fsSLO "https://github.com/gvart/hearth/releases/download/v${VERSION}/hearth-plugins_${VERSION}.tar.gz"
./hearth version
```

The plugins archive is for the hub only: devices never need it, and the installer fetches it by
itself for a device that becomes a hub. Leave it as it is, next to `hearth` (the hub reads it
there, checking every plugin in it against its own list), or put it in the hub's data dir under
`plugins-bundle/`. Without it the hub works, but offers only ntfy offline
([plugins](plugins.md#official-plugins)).

If you would rather run the hub in Docker, skip this step and use the image
(`ghcr.io/gvart/hearth:v0.0.1-rc.15`, the plugins archive included) in the next one.

## 2. Start the hub

```sh
HEARTH_ADMIN_PASSWORD='choose-a-password' ./hearth hub
```

- The hub's TLS certificate names this machine's hostname, its private LAN IPv4 addresses
  (`192.168.x.x`, `10.x.x.x`, `172.16–31.x.x`) and `localhost`. Devices refuse any other name, and
  the install command names the LAN IP, so on one LAN nothing more is needed. A new certificate is
  issued at every start for the addresses of the moment, but devices keep the address they enrolled
  with: give the hub a fixed address (a DHCP reservation) or a DNS name with `--host`.
- `--host` replaces that list with the names and IPs you give, for a DNS name (`--host nas.lan`), a
  VPN address, or an address behind a port forward (for a tailnet, [`--tailscale`](tailscale.md)
  adds the hub's tailnet name for you). Repeat it to add more
  (`--host nas.lan --host 192.168.1.10`). The first one is the address install commands name.
- The hub also answers at **`hearth.local`** on the LAN: it announces that name over mDNS (next to
  the OS's own responder, Bonjour or avahi) and its certificate names it too. It is for your
  browser only; install commands never name it. `--no-lan-name` turns it off, for instance when two
  separate Hearth setups share a LAN (in a cluster, set it on every master or on none).
- `HEARTH_ADMIN_PASSWORD` sets the password of the web UI on the first start. Later starts ignore it;
  change the password with `hearth admin set-password`.
- The hub keeps its database and certificate authority in `~/.local/share/hearth/hub`
  (`/var/lib/hearth/hub` as root; `--data-dir` to choose).

It logs `hub listening` and keeps running in the foreground. Leave it running.

In Docker instead:

```sh
docker run -d --name hearth -p 7443:7443 -p 7080:7080 -v hearth:/var/lib/hearth \
  -e HEARTH_ADMIN_PASSWORD='choose-a-password' \
  ghcr.io/gvart/hearth:v0.0.1-rc.15 hub --host 192.168.1.10
```

In a container the hub sees only the container's own network, so pass `--host` with the host
machine's LAN IP there. Its `hearth.local` announcement does not leave Docker's default bridge
network either: use the IP, or run the container with `--network host` on Linux.

**Firewall.** Devices must reach the hub on TCP ports 7443 and 7080, and browsers looking up
`hearth.local` on UDP port 5353 (mDNS). On macOS with the firewall on, answer **Allow** when macOS
asks whether `hearth` may accept incoming connections. On Linux, open them if you run a firewall
(`sudo ufw allow 7443,7080/tcp` and `sudo ufw allow 5353/udp`).

## 3. Open the web UI and add a device

Open **`http://hearth.local:7080`** from any computer or phone on the LAN (or the hub's IP,
`http://192.168.1.10:7080`, where `.local` names do not resolve, such as some Android browsers and
devices on another VLAN; `http://localhost:7080` on the hub machine). The "Add
device" dialog builds its command for an address the device can reach: the one in your browser if
the certificate names it and it is not `localhost` or a loopback IP, else the hub's first certificate
name that is not loopback (its LAN IP, or your first `--host`). A bare hostname such as `nas` or
`mac.local` in your browser gives way to the LAN IP too, when the hub found one, and `hearth.local`
always does: agents never depend on it. When the certificate names nothing but loopback (a hub
started with `--host localhost`), the dialog warns that the command works on the hub machine only,
and names the hub's LAN addresses to start it with (`--host 192.168.1.10`) instead; reading them is
the audited policy action `hub.addresses.read` (`GET /api/v1/hub/addresses`). The MCP, Homepage and panel-link snippets do the same when
your browser is at `hearth.local`, `localhost` or a bare hostname, so a container without mDNS can
reach the hub; any other address you opened, a reverse proxy's included, stays.

Sign in with the admin password. **Home** walks a new install through its first steps; click
**Add device**. Opening the dialog changes nothing: pick what the device is (**Linux or macOS**,
**Windows** or **Phone**), then click **Create install command**. Tick **This device may become a
hub** first for a device that should also join the hub's cluster as a hub (step 7): the token is
then as sensitive as the hub's CA key, and the dialog asks for your admin password again before it
shows the command. It is unticked by default. The dialog shows a command like:

```sh
curl -fsSL https://raw.githubusercontent.com/gvart/Hearth/v0.0.1-rc.15/deploy/install.sh | HEARTH_TOKEN=hearth2.… sh -s -- --version v0.0.1-rc.15
```

It holds a single-use enrollment token that expires after 15 minutes. The token also names the hub
(`https://192.168.1.10:7443`) and the fingerprint of its CA, so the command needs no hub address.
The device joins under its hostname unless you give it a name under **Name, expiry and labels**: 1
to 63 letters, digits, `.`, `-` or `_`, starting with a letter or digit. The command fetches the
installer of the hub's own release from GitHub over HTTPS and passes `--version`, so the device
gets the same release as the hub. (A hub you built yourself serves the installer instead:
`curl -fsSL http://192.168.1.10:7080/install.sh | HEARTH_TOKEN=hearth2.… sh`.) Keep the dialog open:
it waits for the device and tells you when it joins, with a link to its page.

For an app on a phone, pick **Phone** and click **Create QR code**: the dialog draws the token as a
QR code of a `hearth://enroll` link (see [Enrollment link](spec/enroll-uri-v1.md)). It holds the
token, so it is drawn only when you ask, and removed once a device joined with the token or the
token expired.

The UI also offers to switch to HTTPS. You don't need it to get started;
[HTTPS for the web UI](https.md) explains how when you want it.

## 4. Run the command on the device

On the device (over SSH, say), paste the command as it is.

The installer downloads the agent for the device's platform from GitHub releases, checks its
SHA-256, installs it to `/usr/local/bin/hearth`, enrolls the device and starts the agent as a service
(systemd on Linux, launchd on macOS). It needs root: run as a normal user it uses `sudo` and asks
for your password. It ends with:

```text
hearth: done: this device should show up in the hub UI within seconds
```

The device appears in the UI as soon as its agent connects, typically within a second or two. If the
installer warned `systemd is not running here`, start the agent yourself with the command it
printed.

With **This device may become a hub** ticked, the installer also says whether the device becomes a
hub. Only a Linux device on amd64 or arm64 with at least 1.5 GiB of memory and 2 GiB of free disk
does; it says so (`This device becomes a hub (storage, master)`), installs a second service,
`hearth-hub`, and joins the cluster with it. Anything else (a Pi Zero, an armv7 board, a Mac) says
`This device stays an agent, not a hub` and why. To keep a capable device an agent anyway, add
`--agent-only` at the end of the command (after `sh -s --`).

### Without root

No `sudo` on the device? Run the agent as your own user instead. In the "Add device" dialog, open
**Hearth already installed, or no root?** and copy the **Join only** command. Then on the device:

```sh
VERSION=0.0.1-rc.15
PLATFORM=linux_arm64     # linux_amd64, linux_armv7, darwin_arm64, darwin_amd64
curl -fsSLO "https://github.com/gvart/hearth/releases/download/v${VERSION}/hearth_${VERSION}_${PLATFORM}.tar.gz"
tar -xzf "hearth_${VERSION}_${PLATFORM}.tar.gz" hearth
HEARTH_TOKEN=hearth2.… ./hearth agent join   # the "Join only" command, with ./
./hearth agent run
```

The agent keeps its identity in `~/.local/share/hearth/agent` and runs in the foreground; stop it
with Ctrl+C and start it again with `./hearth agent run` (in `tmux`, or with
`nohup ./hearth agent run > agent.log 2>&1 &`, to keep it running after you log out). Later, the
installer can turn it into a service: it keeps an existing identity only if it is in
`/var/lib/hearth/agent`, so re-enroll with a new token when you switch.

You can also create the token on the hub machine instead of in the UI:

```sh
./hearth token create --hub-url https://192.168.1.10:7443
```

`--hub-url` is the hub address the token names. Add `--name garage-pi` to have the device join
under that name instead of its hostname. A token no device has used yet shows under **Enrollment
tokens** in **Settings**, **Access & tokens** and in `hearth token list`; revoke one you handed out
by mistake there, or with `hearth token revoke <id>`.

### Windows

A Windows PC (64-bit, amd64) runs the agent as a Windows service. In the "Add device" dialog, pick
**Windows**, click **Create install command** and copy its command into an elevated PowerShell (**Run as administrator**),
Windows PowerShell 5.1 or PowerShell 7:

```powershell
$env:HEARTH_TOKEN='hearth2.…'; & ([scriptblock]::Create((irm https://raw.githubusercontent.com/gvart/Hearth/v0.0.1-rc.15/deploy/install.ps1))) -Version v0.0.1-rc.15
```

A hub built from source serves its own copy of the installer at `http://<hub>:7080/install.ps1`, as
it serves `install.sh`, and its command fetches it from there.

It does what `install.sh` does: downloads `hearth_<version>_windows_amd64.zip` from GitHub releases,
checks its SHA-256 against the release's `checksums.txt` (and the Sigstore signature of that file
when `cosign` is installed; without it, it says the signature was not checked), installs
`C:\Program Files\Hearth\hearth.exe`, enrolls the device and starts the service `hearth-agent`. It
clears `HEARTH_TOKEN` as soon as it has read it and hands the token to `hearth agent join` on stdin.
The agent keeps its identity in `C:\ProgramData\Hearth\agent`, which only SYSTEM and Administrators
can read, runs as LocalSystem, starts at boot, is restarted after a crash, and logs to the Windows
event log:

```powershell
Get-WinEvent -FilterHashtable @{LogName='Application'; ProviderName='hearth-agent'} -MaxEvents 20
```

`-Hub https://<hub>:7443` gives another hub address and `-LocalCeiling` keeps the hub from changing
what the agent may do. Re-running the installer upgrades the binary and keeps the identity.

**Upgrade agent** on the device's page works on Windows too, as on Linux: the agent downloads
`hearth_<version>_windows_amd64.zip` (from GitHub, or its `--release-mirror`), checks
`checksums.txt` against its Ed25519 signature and the zip against its SHA-256, renames the running
`hearth.exe` to `hearth.exe.prev` (Windows cannot overwrite a running program, but can rename it),
moves the new one in, and exits. The service manager takes that exit for a crash, and its recovery
action starts the new binary 5 s later (1 minute after the third restart in a day). If the new binary reaches no hub within 5 minutes, or in 3
starts, it puts `hearth.exe.prev` back (moving itself aside to `hearth.exe.failed`, which the next
start removes) and the page says the upgrade was rolled back. An agent started from a shell rather
than as the service, or installed with `-LocalCeiling`, refuses: re-run the installer instead.
`-Uninstall` removes the service and the binary, `-Uninstall -Purge` the
identity too. Without the installer, `hearth agent service install` (from an elevated shell) does
the service part: run it before `hearth agent join`, then `Start-Service hearth-agent`. Interactive
terminals and network edges are not available on Windows.

The web UI streams the Windows event log once its channels are allowed by name, for example
`hearth device capabilities <device-id> --set 'logs=eventlog:Application,eventlog:System'`, or
**Logs** → **Restrict to…** in the device's **Capabilities** card; see [Logs](logs.md).

## 5. See it

The device is in the **Devices** list, online, with its OS, architecture and IP. Click it for its
page: **Overview** shows what it is doing now and what it is, and the other tabs hold its metrics,
containers, logs and settings. Stop the agent and it turns offline after 30 seconds; start it again and it is back at once.

The hub may do nothing on a new device yet. Its **Capabilities** card, on the **Settings** tab of the
device's page, turns each thing on: logs, containers, a terminal, restarts, programs, checks, a scan from there. The
agent applies a change at once, with no restart. Turning on a terminal, programs, restarts or
container control (grouped under **Can change the device**) asks for your password again. To keep that on the device alone, add
`--local-ceiling` at the end of the install command: then only the agent's own `--allow-*` flags
count (see [Guardrails](guardrails.md#device-capability-ceiling)).

After the install command you need not log in to the device again. What the hub may do there is its
**Capabilities** card; a new release is **Upgrade agent** on the same tab (step 8). Neither needs
SSH, a service restart or an edited unit file.

## 6. Find the rest of your network

On **Home** or the **Network** page, click **Scan my network** (or run `hearth network scan` on
the hub machine, or type "scan" in the search bar). A few seconds later **Found on your network** on
Home, and **On your network** on the Network page, list the hosts the hub found on its LAN, each
with a [kind](discovery.md#kinds): router, printer, media, phone, computer, NAS, IoT or unknown.
Each host has one button, the action that fits it, and the rest in its **⋯** menu:

- On a computer-like host, **Install agent** opens the same dialog as in step 3, with the device
  name prefilled from the host's name: click **Create install command** and run it there.
- A printer, TV or router cannot run an agent: **Track** lists it with your devices, seen by every
  scan but not controlled. See [Tracking a host](discovery.md#adopting-a-host).
- **Mark as known** and **Ignore**, in the menu, stop its new-device alerts.

In Docker, the hub sees your LAN only with host networking (see
[In a container](discovery.md#in-a-container)).

Run a Pi-hole? Turn on its official plugin in **Platforms → Connect platform → Pi-hole** and give it
your Pi-hole's URL and app password: the hosts it knows, with their names, join this list, on every
VLAN, and the Pi-hole itself shows as a device whose ad blocking you can turn off and on (see
[Pi-hole](pihole.md)).

Run NetAlertX? Turn on its official plugin in **Platforms → Connect platform → NetAlertX** and give
it your NetAlertX's API URL and token: the devices it knows, with their names, join this list, and
NetAlertX itself shows as a device counting the devices online and new (see
[NetAlertX](netalertx.md)).

Run Prometheus with node-exporter? Turn on its official plugin in **Platforms → Connect platform →
Prometheus** and give it your Prometheus's URL: a device's charts and metric triggers then read the
node-exporter target that is that device, by its address or name (see [Prometheus](prometheus.md)).

## 7. Let the laptop go

A hub on your laptop stops when the laptop sleeps. Add **at least two** hub-capable Linux devices
(step 6, with **This device may become a hub** ticked): each joins the cluster as a hub, and the
**Cluster** page lists them. The first three hubs are masters: each serves the UI, the API and the
agents and holds the CA key. Up to five hubs keep copies of the data (storage); a device added after
that stays an agent. A hub down for 24 hours is removed, and if it was a master another of these hubs
becomes one, so the cluster keeps 3 masters ([Keeping 3 masters](cluster.md#keeping-3-masters)). With two devices besides the laptop, either can die and nothing is lost.

A Mac, or a device you added without the box ticked, stays an agent. To make it a hub, open its page
and click **Make a hub** under **Make this device a hub**, at the bottom of its **Settings** tab: after
your admin password it shows a command to run on the device, which keeps the agent and installs the hub
service next to it. **Make agent-only**, on the **This device as a hub** card of the same tab, takes a
hub out again. See
[A device's page](cluster.md#a-devices-page-make-it-a-hub-or-agent-only).

Before you stop the laptop's hub, open its **Cluster** page, or run `hearth cluster status` on it:

```text
Safe to stop this hub:  yes
```

It says yes once every row the laptop holds has an up-to-date copy on another hub and another master
is live; a hub that just joined needs up to 30 seconds to catch up. See
[Is it safe to stop this hub?](cluster.md#is-it-safe-to-stop-this-hub). Then stop it (Ctrl+C). The
agents move to another master by themselves, and the UI is on every master: open
`http://hearth.local:7080` again, or a device's IP on port 7080, and sign in with the same password.

The laptop's data dir still holds the CA key: delete it (`~/.local/share/hearth/hub`), or keep the
laptop as a hub of the cluster by starting it again later.

## 8. Upgrade the agents

Upgrading a hub from v0.0.1-rc.13? Read [Upgrading from v0.0.1-rc.13](#upgrading-from-v001-rc13)
first: some hub flags are gone, and a hub started with one does not start.

After you upgrade the hub, the **Devices** page marks each device whose agent is older with **Out of
date**. On the device's page, **Overview** says a newer agent is available and **Upgrade** leads to the **Agent version** card on the **Settings** tab, with **Upgrade agent**: after your admin
password, the agent downloads the hub's release from GitHub, checks the release's `checksums.txt`
against its signature with the Hearth release key built into the agent, checks the archive's SHA-256
against it, replaces `/usr/local/bin/hearth` (keeping the old one as `hearth.prev`) and restarts
(on Windows, `C:\Program Files\Hearth\hearth.exe`: see [Windows](#windows)).
The device is back on the new version within seconds; the dialog's **Release** field takes another
release instead of the hub's. On a device that is also a hub, the agent first installs the new
release's plugins archive into `/var/lib/hearth/hub/plugins-bundle/`, checked like the binary; if it
cannot, nothing changes and the upgrade says why (an agent of v0.0.1-rc.13 or older does not do
this yet: re-run the installer on such a hub once). The hub there runs the new version once its
service restarts (`systemctl restart hearth-hub`). From a terminal, on any machine that reaches
the hub's web address:

```sh
hearth device upgrade <device-id> --hub-url http://<hub>:7080   # --version v0.1.0 for another release
```

A device installed with v0.0.1-rc.10 or earlier needs one manual upgrade: its agent cannot upgrade
itself, and its card shows the installer's command instead. Run it on the device once; it keeps the
device's identity, and writes the service unit that lets the agent replace its binary. Every upgrade
after that is remote.
An agent in a Kubernetes pod refuses: upgrade its image in the DaemonSet. So does one started with
`--local-ceiling`: re-run the installer on the device. An agent never goes back to an older release,
and if the new one does not reach a hub, after three restarts or within 5 minutes of running, it puts
the old one back; the device's page then says **Upgrade to vX rolled back**. Releases up to
v0.0.1-rc.11 carry no signature, so an agent refuses to upgrade to them. The hub only
names the version: the device itself downloads the official release from GitHub, so it needs to
reach GitHub, or a local release mirror.

### Devices that cannot reach GitHub

An air-gapped lab keeps a release mirror: a directory laid out as the project's GitHub releases,
`<URL>/<tag>/<asset>`, served over HTTP. On a machine that reaches GitHub, copy a release into it;
`hearth release mirror` checks the release's signature with the key built into it before it writes
anything, and each archive against its SHA-256:

```sh
hearth release mirror v0.0.1-rc.15 /srv/hearth-releases
# /srv/hearth-releases/v0.0.1-rc.15/: checksums.txt, checksums.txt.sig,
#   checksums.txt.sigstore.json, hearth_0.0.1-rc.15_<os>_<arch>.tar.gz for every platform
#   and hearth-plugins_0.0.1-rc.15.tar.gz
cd /srv/hearth-releases && python3 -m http.server 8000   # or any web server
```

Put `deploy/install.sh` of that tag somewhere the devices reach too (the mirror will do), and install
with `--release-mirror` and `--version` (the latest release is looked up on GitHub):

```sh
curl -fsSL http://mirror.lan:8000/install.sh | HEARTH_TOKEN=hearth2.… sh -s -- \
  --release-mirror http://mirror.lan:8000 --version v0.0.1-rc.15
```

The installer downloads from the mirror and writes `--release-mirror` into the agent's service, so
**Upgrade agent** works from there too; a re-run keeps it. On a device installed another way, start
the agent with `hearth agent run --release-mirror <URL>` (or `HEARTH_RELEASE_MIRROR=<URL>`). Mirror a
release before you ask for an upgrade to it. The agent still checks `checksums.txt` against its
signature with the Hearth release key built into it, so a mirror can only serve official releases,
never other binaries. The mirror may be plain `http://`: the signature, not the transport, makes a
release trusted, but anyone on the network then sees which version a device downloads. The URL may
carry no credentials, query or `%`-escapes: an agent reports where it downloaded from, and the hub's
audit log keeps it. With cosign installed on the device, the installer also checks the release's
Sigstore bundle, which may need to reach Sigstore: without cosign, it checks the SHA-256 only, and
the agent the signature on every upgrade.

### Upgrading from v0.0.1-rc.13

The integrations that were built into the hub are official plugins now: Pi-hole, NetAlertX, Beszel,
Prometheus, ntfy, Telegram, the AI providers (OpenAI-compatible and Anthropic), OpenWrt, OPNsense,
UniFi, Proxmox VE, ESPHome, Talos and Kubernetes. Nothing is migrated (Hearth is before 1.0): set
each one up again as a plugin instance. Before you upgrade a hub:

- **Remove the old flags from its unit** (systemd, launchd or your container's command). These are
  unknown flags now, and `hearth hub` exits at once with `unknown flag`: `--pihole-url`,
  `--pihole-password-file`, `--netalertx-url`, `--netalertx-token-file`, `--beszel-url`,
  `--beszel-email`, `--beszel-password-file`, `--prometheus-url`, `--talosconfig`,
  `--talos-context` and `--talos-nodes`. Their `HEARTH_*` variables are ignored (the Talos ones log
  a warning); remove them too.
- **Move your own plugins and indexes.** `--plugin` (`HEARTH_PLUGINS`), `--plugin-index` and
  `--plugin-index-key` are gone too, and also stop the hub. Put an exec plugin's directory under the
  hub's `plugins.d/` and run `hearth plugin enable`; add an index once with
  `hearth plugin index add <URL> --key <its public key>`
  ([Hub plugins](plugins.md#hub-plugins-tiers-and-sources)).
- **Re-add what the upgrade drops.** The Kubernetes clusters, Proxmox VE servers, OpenWrt routers,
  OPNsense firewalls, UniFi controllers and ESPHome devices added under **Platforms** are dropped,
  with their sealed credentials, and the hub logs a warning about them once. ntfy and Telegram
  channels are skipped, with a warning, and listed on the **Notifications** page to add again. An
  old `ai.yaml` leaves AI off until you pick an AI plugin instance under **Settings, AI**.
- **Move automations and runbooks.** `kube_*` actions become `plugin_command` actions of the
  Kubernetes plugin, and the `kube_node` and `talos_node` runbook checks become `plugin_check`. Until
  you move them, the hub leaves those automations and runbooks out and says why.
- **Get the plugins archive.** The plugins other than ntfy ship in the release's
  `hearth-plugins_<version>.tar.gz` ([step 1](#1-download-hearth-on-the-hub-machine)). A hub you run
  from a downloaded binary needs it next to `hearth`; the Docker image includes it. **Upgrade agent**
  from v0.0.1-rc.13 does not fetch it, so re-run the installer once on each device that is a hub.

Each page says what moves and how: [Pi-hole](pihole.md), [NetAlertX](netalertx.md),
[Beszel](beszel.md), [Prometheus](prometheus.md), [Notifications](notifications.md),
[Explain with AI](ai.md), [OpenWrt](openwrt.md), [OPNsense](opnsense.md), [UniFi](unifi.md),
[Proxmox VE](proxmox.md), [ESPHome](esphome.md),
[Talos](talos.md#from-the-built-in-integration) and
[Kubernetes](kubernetes.md#from-the-built-in-integration).

Also new since v0.0.1-rc.13: **Settings → Plugins** installs plugins from the official and community
indexes, a GitHub release or the hub's `plugins.d/` ([Hub plugins](plugins.md#hub-plugins-tiers-and-sources)),
each plugin's README shows on its page, and a dangerous plugin command run from the web UI asks for
the admin password again ([Guardrails](guardrails.md)).

## If it does not show up

| Symptom on the device                                   | Cause and fix                                                                                     |
| ------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `curl: (7) Failed to connect ... port 7080`             | A hub you built yourself serves the installer: wrong address, hub not running, or a firewall (step 2). |
| `enrollment token already used` or `expired`            | Tokens are single use and expire after 15 minutes. Click **Add device** again for a new one.      |
| `verify hub certificate: x509: certificate is not valid for ...` | The hub address in the token (or in `--hub`) is not one of the hub's certificate names (its LAN IPs, or its `--host` list). Restart the hub with `--host` naming it. |
| `enroll with ...: dial tcp ...` or `no such host`       | The device cannot reach the hub at the address in the token (another subnet, a VPN). Re-run with `--hub https://<address>:7443` at the end (after `sh -s --`), an address in the hub's certificate, or restart the hub with `--host` naming one the device reaches. |
| joined, but stays offline                               | The agent is not running (no systemd: start it yourself), or port 7443 is blocked.                |

On the hub, the log says `device enrolled` and then `agent connected` for each device.

## Next

- [Concepts](concepts.md): what the hub, agents, policy and the audit log do.
- [Automations](automations.md): restart a service when a check fails, also [on the device while
  the hub is down](automations.md#running-on-the-device), or [fail a Pi-hole over to a standby by
  moving its address](automations.md#self-heal-pi-hole).
- [Notifications](notifications.md): turn on the official **ntfy** or **Telegram** plugin (it comes
  with the hub), give it your topic or bot, and add a channel under **Notifications**: automations
  tell your phone what happened, and held actions arrive with a link to deny them.
- [Prometheus](prometheus.md) and [Kubernetes](kubernetes.md): bring in what you already run.
- [Beszel](beszel.md): run Beszel? Turn on its official plugin in **Platforms → Connect platform →
  Beszel** with its URL and a read-only user: the systems it monitors show next to your devices,
  with their status and use, and an automation can react to one going down.
- [OpenWrt](openwrt.md): run OpenWrt? Turn on its official plugin in **Platforms → Connect
  platform → OpenWrt** with the router's URL, an rpcd login and, for its self-signed certificate,
  the fingerprint: its clients name the hosts under **On your network**, next to its system info and
  interface traffic.
- [OPNsense](opnsense.md): run OPNsense? Turn on its official plugin in **Platforms → Connect
  platform → OPNsense** with the firewall's https URL, an API key and secret and, for the web GUI's
  self-signed certificate, the fingerprint: its leases and ARP table name the hosts under **On your
  network**, next to its firmware status and interface traffic.
- [Proxmox VE](proxmox.md): run Proxmox? Turn on its official plugin in **Platforms → Connect
  platform → Proxmox** with a node's https URL and port, an API token with only the privileges it
  needs and, for the node's self-signed certificate, the fingerprint: its nodes show as devices, its
  VMs and containers on its **Guests** page, where you start, stop and reboot them.
- [UniFi](unifi.md): run UniFi? Turn on its official plugin in **Platforms → Connect platform →
  UniFi** with the console's or controller's https URL, an API key or a view-only local login and,
  for its self-signed certificate, the fingerprint: its connected clients name the hosts under **On
  your network**, next to its access points, switches and WAN health.
- [Explain with AI](ai.md): optional, off by default. Set up the official **OpenAI-compatible**
  plugin for a local Ollama (or **Anthropic**) under **Platforms → Connect platform**, pick it in
  **Settings, AI**, and a device page's **Explain** asks it what is wrong, from redacted evidence you
  can read first. It never runs anything. Do something once in a terminal opened with **Record for a runbook**,
  and **Make a runbook** drafts a runbook from it, unsaved, in the runbook editor.
- [Plugins on devices](plugins.md#plugins-on-devices): your own program for a GPIO relay or a USB
  sensor, uploaded once and run on the device within its **Capabilities**.
- [WASM plugins](plugins.md#wasm-plugins): an integration in Go, Rust or any language that builds
  for WebAssembly, run by the hub in a sandbox that reaches only the hosts its manifest allows.
- [Hub plugins](plugins.md#hub-plugins-tiers-and-sources): install WASM plugins from a signed index
  in **Settings → Plugins** (or a GitHub release with `hearth plugin install github.com/owner/repo`),
  pick a version, and add your own device's address before it runs. Add an index (yours, or one you trust) with
  `hearth plugin index add https://…/index.json --key <its public key>`, or run your own plugin from
  the hub's `plugins.d/` with `hearth plugin enable`.
- [Cluster mode](cluster.md): several hubs, no leader, that keep working when one dies. Started on a
  laptop? Before you stop it, its Cluster page (or `hearth cluster status`) says whether it is
  [safe to stop](cluster.md#is-it-safe-to-stop-this-hub).
- [Tailscale](tailscale.md): `hearth hub --tailscale` to open the UI from your phone anywhere on your
  tailnet, to add devices over it (they fail over to another master over it too), and to cluster hubs
  at other sites over it, with no port forwarded.
- [Security model](security.md): what protects your devices.
