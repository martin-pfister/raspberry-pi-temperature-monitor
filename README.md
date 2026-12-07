# Raspberry Pi temperature monitor

Docker Compose setup that turns a Raspberry Pi (or any small Linux box) plus
a TEMPer USB temperature sensor into a self-hosted monitoring appliance:

- reads the sensor **every minute** through the kernel hidraw interface and
  keeps the minute readings **in RAM only**
- appends one fsynced line **every 15 minutes** (:00/:15/:30/:45) to a plain
  append-only log — never deletes old lines
- serves the web page itself on port 8080 (published as :80): the top line
  shows the current minute's temperature, the chart the 15-minute values of
  the last 7 days (drawn with the vendored [uPlot](https://github.com/leeoniya/uPlot))
- exposes it publicly via an [OpenTunnel](https://opentunnel.xyz) tunnel
  (plus on the LAN via the published port)
- optionally exposes SSH to the host through the same tunnel (SSH wrapped in
  TLS)
- sends a daily status push at 08:00 local time (current temperature) via
  Pushover

Everything is **one Go program built only from the standard library** —
no cron, no bash, no libusb, no gnuplot, no separate web server. Designed to
be unattended: everything survives reboots, the container runs as a normal
user (the sensor is reached through a host udev rule instead of root), and
the whole appliance is one compose project — so an OS reinstall reduces to
"install Docker, run compose up".

## The sensor

Metal TEMPer sticks only (the plastic TEMPer2/TEMPerHUM devices are not
supported). The device/firmware table follows
[ccwienk/temper](https://github.com/ccwienk/temper) (temper.py by Pham
Urwen, MIT — thank you):

| Product | USB ID      | Firmware         | Divisor |
| ------- | ----------- | ---------------- | ------- |
| TEMPer  | `0c45:7401` | `TEMPerF1.2`     | 256     |
| TEMPer  | `0c45:7401` | `TEMPerF1.4`     | 256     |
| TEMPer  | `0c45:7401` | `TEMPer1F1.`     | 256     |
| TEMPer  | `413d:2107` | `TEMPerGold_V3.1`| 100     |
| TEMPer  | `1a86:e025` | `TEMPerGold_V3.3`| 100     |
| TEMPer  | `1a86:e025` | `TEMPerGold_V3.4`| 100     |
| TEMPer  | `3553:a001` | `TEMPerGold_V3.5`| 100     |

The stick is queried for its firmware string and the temperature; the
divisor above turns the raw signed big-endian value into °C, and the result
is calibrated with `SENSOR_OFFSET` from `.env`. An **unknown firmware is
rejected with an error** (firmware string + raw hex) — never guessed at.
A reading of `0x4e20` means "no value" and is treated as a failed read.

## How it works

```
TEMPer USB sensor (metal stick, /dev/hidrawN on USB interface 1)
  └─ HOST udev rule: hidraw node → 0660 root:temper  ← the one piece of host config
       │
       ▼  bind mount of the host's live /dev + device-cgroup rule (hidraw major only)
┌─ container "monitor" (built from ./monitor) ─────────────────────────────┐
│ one Go binary (PID 1), non-root uid 1000 (+ temper GID):                 │
│   every minute        read /dev/hidrawN (own hidraw implementation)      │
│                       → kept in RAM only                                 │
│   every 15 min        :00/:15/:30/:45 → append that minute's reading to  │
│                       /data/temperature_log (fsynced; fallback: the      │
│                       latest reading of the last 5 min, else nothing)    │
│   every request       render the page: current line + inlined chart JSON │
│   daily 08:00 local   Pushover status push (creds from .env)             │
└──────────────────────────────────────────────────────────────────────────┘
                     ▲
                     │ route: temperature → monitor:8080
                     │ (TLS ends in the tunnel; the relay only sees the SNI)
┌─ container "tunnel" (ghcr.io/martin-pfister/portable-opentunnel) ────────┐
│ outbound-only bridge to the opentunnel.xyz relay — no published ports,   │
│ works behind CGNAT. Public URLs (under the same tunnel id, which         │
│ persists in data/tunnel-state/ across restarts and image updates):       │
│   https://temperature.<tunnel-id>.opentunnel.xyz   the temperature page  │
│   https://ssh.<tunnel-id>.opentunnel.xyz   TLS-wrapped SSH (opt-in)      │
└──────────────────────────────────────────────────────────────────────────┘
```

The tunnel deliberately has **no dependency on monitor** — a broken monitor
must never take the tunnel (and with it SSH access) down.

## Files

```
compose.yml     the stack: monitor (Go program) + tunnel
setup.sh        interactive setup (Docker, hidraw udev rule, .env, calibration)
monitor/        the Go program (main.go, temper/, logstore/, site/, sched/, pushover/)
                + Dockerfile + vendored uPlot (site/web/static/)
.env.example    template for the gitignored .env
data/           all state (gitignored): temperature_log, tunnel-state/
```

## Sensor access: how the container reaches /dev/hidrawN

The sensor is read through a **hidraw** device node (`/dev/hidrawN`), with
hidraw support built into the Raspberry Pi OS kernel (major **242** — check
with `grep hidraw /proc/devices`). Two facts make hidraw nodes awkward for
containers: the number N can change on every replug, and new nodes appear
only when the device is (re)connected — possibly long after the container
started. The solution mirrors the old `/dev/bus/usb` approach:

- **udev rule (host):** every hidraw node of the sensor gets
  `0660 root:temper` (`/etc/udev/rules.d/99-tempsensor.rules`), so the
  container's non-root user (uid 1000, supplementary group `temper`) can
  open it.
- **live /dev bind mount:** the container mounts the host's `/dev`. This is
  the live devtmpfs — like the old `/dev/bus/usb` mount, nodes that appear
  or disappear later (replug, reboot, sensor plugged in after start) are
  visible inside the container immediately, without restarting it. The Go
  program re-scans on every read and always opens the current node.
- **device cgroup rule is the real gate:** the container is not privileged
  and not root; it may access exactly one device class — the hidraw major
  (`c 242:* rmw`). Every other node under that mount (disks, serial, …) is
  unreachable: the cgroup blocks it, and node permissions block it too.
  If a different kernel uses another hidraw major, set `HIDRAW_MAJOR` in
  `.env` — nothing else changes.

The application itself finds the sensor in `/sys` by USB ID, uses the
hidraw node of **USB interface 1**, sends the firmware/temperature queries
with plain `write(2)` and reads replies with a timeout; each read closes
the device.

## Setup on a fresh Raspberry Pi OS

1. Flash Raspberry Pi OS (64-bit Lite), boot, get network + SSH.
2. Get this repo onto the Pi (git clone, rsync or scp), plug in the TEMPer
   sensor, then `cd` into the repo and run:

   ```bash
   ./setup.sh
   ```

   The script is interactive and idempotent (safe to re-run — existing
   values are offered as defaults, including the SSH question, which
   defaults to the current `.env` state). It:

   - installs Docker if it is missing
   - sets up hidraw access for the sensor (fixed-GID group `temper` +
     hidraw udev rule — no root binary anywhere, the container runs as a
     normal user) and reports the hidraw major
   - asks for the website title, the website language (`de`/`en` — also
     selects the weekday labels in the chart) and the time zone
   - asks whether to expose SSH through the tunnel (default = the current
     `.env` state) and whether to use Pushover (token + user key)
   - builds and starts the stack, then calibrates the sensor: reads the
     raw value, asks what a reference thermometer shows, and writes the
     offset to `.env`
   - prints the public web + SSH URLs and the SSH client config snippet

3. Verify (next section). Reboot-safe by design: Docker starts on boot,
   every service has `restart: unless-stopped`, the udev rule re-applies
   when the sensor enumerates, and the program handles a sensor that
   appears later (it retries every minute; the page then reports the
   sensor as unreachable with the last value).

Make sure `data/temperature_log` contains the latest history **before**
starting (copy it from the old SD) — the container appends to it. Without
`.env` everything except the daily push still works.

If you prefer doing the steps by hand, this is what the script automates:

```bash
curl -fsSL https://get.docker.com | sudo sh

sudo groupadd -g 3000 temper
echo 'SUBSYSTEM=="hidraw", ATTRS{idVendor}=="0c45", ATTRS{idProduct}=="7401", MODE="0660", GROUP="temper"' \
  | sudo tee /etc/udev/rules.d/99-tempsensor.rules
sudo udevadm control --reload
sudo udevadm trigger --action=add --subsystem-match=hidraw

cp .env.example .env   # then edit: SITE_TITLE, WEBSITE_LANG, TZ, SENSOR_OFFSET, PUSHOVER_*
chmod 0600 .env

# all state lives in data/ — create the bind-mount dirs as YOUR user
# (letting Docker create them makes them root-owned, and the non-root
# monitor/tunnel containers could not write to them)
mkdir -p data/tunnel-state
# the tunnel image runs as its own non-root user ("ot") — hand it the dir:
docker create --name ot-tmp ghcr.io/martin-pfister/portable-opentunnel:latest
docker cp ot-tmp:/etc/passwd - | tar -xO | grep ^ot        # e.g. ot:x:100:101
sudo docker rm ot-tmp
sudo chown 100:101 data/tunnel-state                        # that uid:gid

# optional: expose SSH through the tunnel (TLS-wrapped) — see README:
#   echo 'SSH_ROUTE=ssh=host.docker.internal:22' >> .env
sudo docker compose up -d --build
```

## Verify

```bash
sudo docker compose ps                                 # 2 services running
sudo docker compose exec monitor /app/monitor read --verbose   # sensor read
sudo docker compose exec monitor /app/monitor read --raw       # uncalibrated
sudo docker compose exec monitor /app/monitor push     # manual daily push
tail -2 data/temperature_log                           # one new line per 15 min
curl -fsS http://<pi-ip>/ | head -30                   # page on the LAN
curl -fsS http://<pi-ip>/healthz                       # healthcheck target

# the public URLs:
sudo docker compose exec tunnel portable-opentunnel url --dir /state temperature ssh
curl -fsS https://temperature.<tunnel-id>.opentunnel.xyz/ | head -30    # via internet
```

What to watch: the top line changes every minute; a new log line appears
every 15 minutes in the format `2026-12-07 14:15+01:00 21.37`; the chart
shows the last 7 days with weekday names in the site language. The program
logs each slot, sensor failures and pushes: `sudo docker compose logs -f
monitor`.

## SSH through the tunnel

SSH is **opt-in**: the compose route `ssh` exists only when `SSH_ROUTE` is
set in `.env` (`./setup.sh` asks, defaulting to the current state; the
manual line is `SSH_ROUTE=ssh=host.docker.internal:22`; changing it takes
effect on the next `docker compose up -d`). The tunnel container then
reaches the Pi's own sshd via `host.docker.internal:22` (the sshd must
listen on port 22 — the default; adjust the route target if you moved it).

OpenTunnel routes are TLS-only from the visitor side, so the SSH stream is
**wrapped in TLS by a small proxy on the client machine**. The tunnel client
terminates TLS and pipes the decrypted bytes to sshd — the relay only ever
sees the SNI, never the SSH protocol.

Get the SSH route URL:

```bash
sudo docker compose exec tunnel portable-opentunnel url --dir /state ssh
# https://ssh.<tunnel-id>.opentunnel.xyz
```

### Client setup (macOS / Linux — no extra software)

Add this to `~/.ssh/config` on the machine you want to connect from:

```
Host my-monitor
    HostName ssh.<tunnel-id>.opentunnel.xyz
    Port 443
    User <your-pi-user>
    ProxyCommand openssl s_client -quiet -connect %h:%p -servername %h
```

Then simply: `ssh my-monitor`

How it works:

- ssh opens no TCP connection itself; `ProxyCommand` spawns
  `openssl s_client`, which establishes the TLS session to
  `ssh.<tunnel-id>.opentunnel.xyz:443` (SNI via `-servername`, certificate
  verified against the system trust store) and wires its stdin/stdout to
  ssh as the transport.
- The Pi's SSH host key is checked as usual — first use adds
  `[ssh.<tunnel-id>.opentunnel.xyz]:443` to `known_hosts`.
- `openssl` is preinstalled on macOS (the LibreSSL variant behaves the
  same) and on virtually every Linux.

This exact snippet was tested working end-to-end on 2026-12-05.

### Security notes

- The route name `ssh` is *guessable*: route names don't appear in
  certificate transparency logs, but an obvious name is an obvious guess.
  Effectively the Pi's sshd is internet-exposed behind TLS. Keep
  authentication key-only.
- sshd sees the tunnel container's loopback address as the client, not the
  visitor's IP. portable-opentunnel can prepend a PROXY protocol header
  carrying the real address if you ever need it (see its project docs).

## Troubleshooting

- **`read` fails with "no supported TEMPer sensor found"**: the sensor is
  not plugged in, is a plastic model, or the HID driver is not bound.
  Check `ls /dev/hidraw*` and `lsusb`; the udev rule only sets permissions,
  it does not create nodes. Replug the stick, then re-run
  `sudo udevadm trigger --action=add --subsystem-match=hidraw`.
- **`read` fails with "unknown firmware"**: the stick is a model outside
  the table above. The error shows the firmware string and the raw hex —
  do not guess a divisor; open an issue instead.
- **Permission denied on /dev/hidrawN**: check `ls -l /dev/hidraw*` on the
  host (must be `root temper 0660`), re-run `udevadm trigger ...`, and make
  sure `TEMPER_GID` in `.env` matches the host GID of `temper`.
- **Sensor node number changed** (`hidraw0` → `hidraw1`): expected after
  replug/reboot — the live /dev mount plus re-scanning handle it, nothing
  needs adjusting.
- **Container cannot open the device** (EPERM although the node is 0660):
  the hidraw major differs from the compose default. `grep hidraw
  /proc/devices` and set `HIDRAW_MAJOR` in `.env`, then
  `sudo docker compose up -d`.
- **Page shows "sensor unreachable"**: the newest reading is more than
  3 minutes old. Check `docker compose logs monitor` — the program logs
  every state change; the page keeps showing the last value with its time.
- **Missing lines in the log**: a slot is logged only when a valid reading
  exists (that minute's, or any from the last 5 minutes). During sensor
  outages longer than 5 minutes, lines are skipped — gaps stay in the log
  and the chart breaks the line there.
- **Clock jumped backwards** (Pi has no RTC): `Append` refuses to write a
  slot older than the last logged entry and logs it — nothing is corrupted.
- **Pushover push fails**: the API response tells you which credential is
  wrong. `{"token":"invalid"}` → application token wrong;
  `{"user":"invalid"}` → wrong user key, or a *group* key whose members have
  no active devices — check your pushover.net dashboard (the personal
  "User Key" is on the main page). Network errors are retried
  automatically.
- **No push at all**: `PUSHOVER_TOKEN`/`PUSHOVER_USER` missing — the push
  is disabled with a log line at startup. Note there is **no catch-up
  push** after a late start: a start after 08:00 waits for the next day.
- **Finding the public URL**: `sudo docker compose exec tunnel
  portable-opentunnel url --dir /state temperature` (or read it from
  `docker compose logs tunnel`). Note: `url` **without a route name** prints
  an unrelated random-name URL — always pass the route name (`temperature`,
  `ssh`).
- **Page unreachable through the tunnel after the monitor was recreated**:
  the tunnel forwards to `monitor:8080` by compose DNS; restart the tunnel
  once (`sudo docker compose restart tunnel`) if the public URL stops
  responding after the monitor container was rebuilt/recreated.
- **Tunnel crash-loops on first start (bind-mounted state)**: the tunnel
  image runs as its own non-root user (`ot`) and needs write access to
  `data/tunnel-state/`. `setup.sh` chowns the directory automatically
  (uid resolved from the image's `/etc/passwd`); by hand:
  `docker create --name t ghcr.io/martin-pfister/portable-opentunnel:latest`,
  `docker cp t:/etc/passwd - | tar -xO | grep ^ot`, chown the directory with
  that `uid:gid`, `docker rm t`.

## Data & backups

Everything stateful lives under `data/` as plain, gitignored files — no
Docker named volumes, so even `docker compose down -v` cannot lose state:

- `data/temperature_log` — one reading every 15 minutes, format
  `YYYY-MM-DD HH:MM±HH:MM <temp>` (old lines without an offset keep
  working). Never truncated or rotated — back it up before reinstalling
  the OS. Lines are append-only; gaps stay as gaps.
- `data/tunnel-state/` — the tunnel identity. **Keep it** (or copy it) and
  the public URLs stay the same; deleting it mints a new URL on next start.

### SD card wear

The application is deliberately gentle on the SD card: it writes **one
fsynced line per 15 minutes** (≈ 96 × ~30 bytes per day) and nothing else —
no webroot, no temp files, all other readings live in RAM. On the host
side, worth checking on a Pi: keep `journald` volatile (`Storage=volatile`
in `/etc/systemd/journald.conf`), mount the root fs with `noatime`, and
avoid swap on the SD card.

## Maintenance

- Logs: `sudo docker compose logs -f` (append `monitor` or `tunnel` to
  scope it). The monitor logs every 15-minute slot and every sensor state
  change.
- The stack has **no auto-updates by design**. To update:
  ```bash
  git pull
  sudo docker compose build monitor
  sudo docker compose up -d
  ```
  (The tunnel image updates would be `docker compose pull`, but the tunnel
  is not touched by monitor updates; its URL survives everything — the
  identity lives in `data/tunnel-state/`.) `.env` and `data/` are
  gitignored — git never touches configuration or state.
- Recalibrate anytime with `./setup.sh` — it offers to keep or redo the
  calibration against a reference thermometer — or by hand:
  ```bash
  sudo docker compose exec -T monitor /app/monitor read --raw
  # then set SENSOR_OFFSET = reference − raw in .env and:
  sudo docker compose up -d
  ```

## Development

```bash
cd monitor
go test ./...       # standard library only, no network needed
```

## License

MIT — see [LICENSE](LICENSE), with these exceptions:

- `monitor/site/web/static/uplot.*` is
  [uPlot](https://github.com/leeoniya/uPlot) v1.6.32 by Leon Sorokin,
  MIT-licensed — its license file is vendored next to it
  (`uplot.LICENSE`).
- The device table and the sensor protocol follow
  [ccwienk/temper](https://github.com/ccwienk/temper) (temper.py by Pham
  Urwen, MIT; based on urwen/temper).
