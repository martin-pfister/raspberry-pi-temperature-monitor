# Raspberry Pi temperature monitor

Docker Compose setup that turns a Raspberry Pi (or any small Linux box) plus
a TEMPer USB temperature sensor into a self-hosted monitoring appliance:

- logs the temperature every 15 minutes to a plain-text file
- renders a rolling 7-day SVG chart with gnuplot, hourly
- serves it publicly via an [OpenTunnel](https://opentunnel.xyz) tunnel
  (plus on the LAN via Caddy on port 80)
- exposes SSH to the host through the same tunnel (SSH wrapped in TLS)
- sends a daily status push (current temperature) via Pushover

The sensor is the [PCsensor TEMPer with gold USB probe](https://pcsensor.com/product/pcsensor-temperature-logger-temper-with-gold-usb-probe/)
(USB ID `0c45:7401`, a HID device read through libusb).

Designed to be unattended: everything survives reboots, no root is needed
anywhere (the sensor is accessed through a host udev rule instead of a
setuid binary), and the whole appliance is one compose project — so an OS
reinstall reduces to "install Docker, run compose up".

## How it works

```
TEMPer USB sensor (0c45:7401, /dev/bus/usb/001/00X)
  └─ HOST udev rule: node → 0660 root:temper      ← the one piece of host config
       │
       ▼  /dev/bus/usb bind mount + device_cgroup_rule (char-major 189)
┌─ container "monitor" (built from ./monitor) ────────────────────┐
│ supercronic (PID 1), runs as non-root uid 1000 (+ temper GID):  │
│   */15 * * * *  /app/log_temperature.sh                         │
│                 pcsensor -a 1:-0.8 → appends to /data/temperature_log
│   0  * * * *    /app/update_website.sh                          │
│                 gnuplot → /tmp/temperature.svg                  │
│                 → /srv/webroot/index.html                       │
│   0  8 * * *    /app/send_status.sh                             │
│                 current temp → Pushover (creds from .env)       │
└─────────────────────────────────────────────────────────────────┘
                     │ volume → bind mount data/webroot (read-only here)
                     ▼
┌─ container "caddy" (official caddy:2-alpine) ───────────────────┐
│ serves /srv/webroot on :80 (TLS is terminated by the tunnel     │
│ container in front of it — see caddy/Caddyfile)                 │
└─────────────────────────────────────────────────────────────────┘
                     ▲
                     │ routes: web → caddy:80 · ssh → host:22
                     │ (TLS ends in the tunnel; the relay only sees the SNI)
┌─ container "tunnel" (ghcr.io/martin-pfister/portable-opentunnel) ┐
│ outbound-only bridge to the opentunnel.xyz relay — no published  │
│ ports, works behind CGNAT. Public URLs (both under the same      │
│ tunnel id, which persists in data/tunnel-state/ across restarts, │
│ compose down/up and image updates):                              │
│   https://web.<tunnel-id>.opentunnel.xyz   the temperature page  │
│   https://ssh.<tunnel-id>.opentunnel.xyz   TLS-wrapped SSH       │
└──────────────────────────────────────────────────────────────────┘
```

## Files

```
compose.yml     the stack: monitor + caddy + tunnel
setup.sh        interactive setup (Docker, USB, .env questions, calibration)
monitor/        the sensor/render/push container (Dockerfile, crontab, scripts)
caddy/Caddyfile :80 → /srv/webroot (a TLS site block is commented in)
.env.example    template for the gitignored .env
data/           all state (gitignored): temperature_log, webroot/, tunnel-state/
```

## Setup on a fresh Raspberry Pi OS

1. Flash Raspberry Pi OS (64-bit Lite), boot, get network + SSH.
2. Get this repo onto the Pi (git clone, rsync or scp), plug in the TEMPer
   sensor, then `cd` into the repo and run:

   ```bash
   ./setup.sh
   ```

   The script is interactive and idempotent (safe to re-run — existing
   values are offered as defaults). It:

   - installs Docker if it is missing
   - sets up USB access for the sensor (fixed-GID group `temper` + udev
     rule — no root binary anywhere, the container runs as a normal user)
   - asks for the website title, the website language (`de`/`en` — also
     selects the weekday labels in the chart) and the time zone
   - asks whether to use Pushover and, if yes, for the token + user key
   - calibrates the sensor: reads the raw value, asks what a reference
     thermometer shows, and writes the offset to `.env`
   - builds and starts the stack, then prints the public web + SSH URLs
     and the SSH client config snippet

3. Verify (next section). Reboot-safe by design: Docker starts on boot,
   every service has `restart: unless-stopped`, and the udev rule
   re-applies when the sensor enumerates.

Make sure `data/temperature_log` contains the latest history **before**
starting (copy it from the old SD) — the container appends to it. Without
`.env` everything except the daily push still works.

If you prefer doing the steps by hand, this is what the script automates:

```bash
curl -fsSL https://get.docker.com | sudo sh

sudo groupadd -g 3000 temper
echo 'SUBSYSTEMS=="usb", ACTION=="add", ATTRS{idVendor}=="0c45", ATTRS{idProduct}=="7401", MODE="0660", GROUP="temper"' \
  | sudo tee /etc/udev/rules.d/99-tempsensor.rules
sudo udevadm control --reload
sudo udevadm trigger --action=add --attr-match=idVendor=0c45 --attr-match=idProduct=7401

cp .env.example .env   # then edit: SITE_TITLE, WEBSITE_LANG, TZ, SENSOR_OFFSET, PUSHOVER_*
chmod 0600 .env

# all state lives in data/ — create the bind-mount dirs as YOUR user
# (letting Docker create them makes them root-owned, and the non-root
# monitor/tunnel containers could not write to them)
mkdir -p data/webroot data/tunnel-state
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
sudo docker compose ps                            # 3 services running
sudo docker compose run --rm monitor /usr/local/bin/pcsensor   # sensor read
sudo docker compose run --rm monitor /app/log_temperature.sh   # manual entry
tail -2 data/temperature_log
sudo docker compose run --rm monitor /app/update_website.sh    # manual render
sudo docker compose exec caddy ls -l /srv/webroot
sudo docker compose run --rm monitor /app/send_status.sh       # manual push
curl -fsS http://<pi-ip>/ | head -30               # page on the LAN

# the public URLs (tunnel routes "web" and "ssh"):
sudo docker compose exec tunnel portable-opentunnel url --dir /state web ssh
curl -fsS https://web.<tunnel-id>.opentunnel.xyz/ | head -30    # via internet
```

Scheduled jobs are visible in the logs: `sudo docker compose logs monitor`
shows every run; the log file grows every 15 min, the page refreshes hourly.

## SSH through the tunnel

SSH is **opt-in**: the compose route `ssh` exists only when `SSH_ROUTE` is
set in `.env` (`./setup.sh` asks; the manual line is
`SSH_ROUTE=ssh=host.docker.internal:22`; changing it takes effect on the
next `docker compose up -d`). The tunnel container then reaches the Pi's
own sshd via `host.docker.internal:22` (the sshd must listen on port 22 —
the default; adjust the route target if you moved it).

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

### Client setup (alternative: stunnel)

If you prefer a persistent local listening port instead of a ProxyCommand
(`brew install stunnel` / `apt install stunnel`):

```
# ~/.stunnel/my-monitor-ssh.conf   then run: stunnel ~/.stunnel/my-monitor-ssh.conf
client = yes
accept  = 127.0.0.1:22
connect = ssh.<tunnel-id>.opentunnel.xyz:443
sni     = ssh.<tunnel-id>.opentunnel.xyz
verifyChain = yes
CAfile  = /etc/ssl/cert.pem      ; macOS. Debian: /etc/ssl/certs/ca-certificates.crt
```

Then `ssh -p 22 <your-pi-user>@127.0.0.1` (add `HostKeyAlias my-monitor` to
your ssh config to keep `known_hosts` clean). The local `accept` port is
just a free port on the *client* machine — if it already runs an sshd on
22, pick another one (e.g. 22022) and use it in the `ssh -p` as well.

### Security notes

- The route name `ssh` is *guessable*: route names don't appear in
  certificate transparency logs, but an obvious name is an obvious guess.
  Effectively the Pi's sshd is internet-exposed behind TLS. Keep
  authentication key-only.
- For an unguessable URL instead, register the SSH route *without* a name:
  change the compose command to `up web=caddy:80 127.0.0.1:22 --dir /state`
  — a random route name is assigned; read it from `docker compose logs
  tunnel` and put that hostname into the client config.
- sshd sees the tunnel container's loopback address as the client, not the
  visitor's IP. portable-opentunnel can prepend a PROXY protocol header
  carrying the real address if you ever need it (see its project docs).

## Troubleshooting

- **`pcsensor` prints `Could not open USB device: -3`** inside the container:
  the node is not accessible. Check `ls -l /dev/bus/usb/*/` on the host
  (must be `root temper 0660`), re-run `udevadm trigger ...`, and make sure
  `TEMPER_GID` in compose matches the host GID of `temper`.
- **Sensor node path changed** (`001/004` → `001/003` etc.): expected after
  replug/reboot — the whole `/dev/bus/usb` tree is mounted and the device
  cgroup rule covers all USB nodes, so nothing needs adjusting.
- **German weekday labels missing** in the plot: the container generates
  `de_DE.UTF-8` at build; if the image was built from a modified Dockerfile
  without that step, labels fall back to English.
- **Empty lines in the log**: `pcsensor` exits 0 even on failure;
  `log_temperature.sh` skips empty reads — an absent line usually means the
  sensor was momentarily unreadable (e.g. right after boot). Check
  `docker compose logs monitor`.
- **Pushover push fails**: the API response tells you which credential is
  wrong. `{"token":"invalid"}` → application token wrong;
  `{"user":"invalid"}` → wrong user key, or a *group* key whose members have
  no active devices — check your pushover.net dashboard (the personal
  "User Key" is on the main page).
- **Finding the public URL**: `sudo docker compose exec tunnel
  portable-opentunnel url --dir /state web` (or read it from
  `docker compose logs tunnel`). Note: `url` **without a route name** prints
  an unrelated random-name URL — always pass the route name (`web`, `ssh`).
- **Page unreachable through the tunnel after caddy was recreated**:
  the tunnel forwards to `caddy:80` by compose DNS; restart the tunnel once
  (`sudo docker compose restart tunnel`) if the public URL stops responding
  after caddy was rebuilt/recreated.
- **The link in the daily push is missing or old**: it comes from
  `TUNNEL_URL` in `.env`, which `setup.sh` writes after the first start.
  If the tunnel identity was ever deleted (new URL), re-run `./setup.sh`
  or update `TUNNEL_URL` manually, then `sudo docker compose up -d`.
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
  `YYYY-MM-DD HH:MM <temp>`. Back it up before reinstalling the OS.
- `data/webroot/` — the rendered page, regenerated hourly; nothing to
  back up.
- `data/tunnel-state/` — the tunnel identity. **Keep it** (or copy it) and
  the public URLs stay the same; deleting it mints a new URL on next start.

## Maintenance

- Logs: `sudo docker compose logs -f` (append `monitor`, `caddy` or `tunnel`
  to scope it).
- The stack has **no auto-updates by design**. On a visit (or whenever you
  like):
  ```bash
  sudo docker compose pull            # update caddy + tunnel images
  sudo docker compose up -d --build   # apply them + rebuild the monitor image
  ```
  The tunnel URL survives image updates — the identity lives in
  `data/tunnel-state/`.
- Sensor readings land in `data/temperature_log` (chart = rolling 7-day
  window). Back that file up before OS changes.
- Recalibrate anytime with `./setup.sh` — it offers to keep or redo the
  calibration against a reference thermometer.

## License

MIT — see [LICENSE](LICENSE), with one exception: `monitor/src/pcsensor.c`
(and the binary built from it) comes from
[shakemid/pcsensor-temper](https://github.com/shakemid/pcsensor-temper) —
originally by Juan Carlos Perez, based on Temper.c by Robert Kavaler, with a
libusb-1.0 port by K.Cima — and keeps its original BSD-style license (see the
header inside the file).
