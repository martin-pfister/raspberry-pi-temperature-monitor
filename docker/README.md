# Docker variant of the temperature-monitor monitor

Containerized rebuild of the temperature monitor — the **recommended path for
the fresh Raspberry Pi OS install**. The whole appliance is one compose
project: the cron pipeline in the `monitor` container, the website in the
official `caddy` container, connected via the shared `webroot` volume.

The old bare-metal rebuild checklist in the main README stays as reference.
The daily 8:00 Pushover status was **reintroduced** on 2026-12-05 (daily
status only, like the old system); credentials come from the gitignored
`docker/.env` (see `.env.example`). ddclient stays dropped (part of the old
direct-exposure architecture).

Tested live on the Pi 3 B (Bookworm) on 2026-12-04/05; meant to be carried
over 1:1 to the fresh Trixie install.

## Architecture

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
                     │ volume `webroot` (mounted read-only here)
                     ▼
┌─ container "caddy" (official caddy:2-alpine) ───────────────────┐
│ serves /srv/webroot on :80 (TLS is terminated by the tunnel     │
│ container in front of it — see docker/caddy/Caddyfile)          │
└─────────────────────────────────────────────────────────────────┘
                     ▲
                     │ route web → caddy:80 (TLS ends in the tunnel,
                     │ the relay only sees the TLS SNI, never plaintext)
┌─ container "tunnel" (ghcr.io/martin-pfister/portable-opentunnel) ┐
│ outbound-only bridge to the opentunnel.xyz relay — no published  │
│ ports, works behind CGNAT. Public URL (route name "web"):        │
│   https://web.<tunnel-id>.opentunnel.xyz                         │
│ The tunnel identity persists in the `tunnel-state` volume, so    │
│ the URL survives restarts, compose down/up and image updates.    │
└──────────────────────────────────────────────────────────────────┘
```

## Files

```
docker/
├── compose.yml            3 services (monitor, caddy, tunnel) + shared volumes
├── README.md              this file
├── .env.example           template for the gitignored .env (Pushover credentials)
├── caddy/Caddyfile        :80 → /srv/webroot  (site block for TLS commented in)
└── monitor/
    ├── Dockerfile         2-stage: gcc+libusb build → slim runtime
    ├── crontab            supercronic format, 3 jobs (incl. daily Pushover)
    ├── src/               pcsensor.c + Makefile (copy of sensor/pcsensor-temper)
    └── scripts/           log_temperature.sh, update_website.sh, gnuplot.txt,
                           send_status.sh, pcsensor-celsius — adapted for the
                           container paths (send_status reads PUSHOVER_* env)
```

## Host prerequisites (run once per OS install)

```bash
# 1) Docker engine + compose plugin (official repo)
curl -fsSL https://get.docker.com | sudo sh

# 2) USB device access: fixed GID group + udev rule
sudo groupadd -g 3000 temper
echo 'SUBSYSTEMS=="usb", ACTION=="add", ATTRS{idVendor}=="0c45", ATTRS{idProduct}=="7401", MODE="0660", GROUP="temper"' \
  | sudo tee /etc/udev/rules.d/99-tempsensor.rules
sudo udevadm control --reload
sudo udevadm trigger --action=add --attr-match=idVendor=0c45 --attr-match=idProduct=7401
ls -l /dev/bus/usb/*/   # TEMPer node must show: crw-rw---- root temper
```

The GID 3000 must match `TEMPER_GID` in `compose.yml` (default 3000).
Why a group and not setuid/666: see main README — no root binary anywhere,
and the container runs as a normal user.

## Run

Put this repo anywhere on the Pi (e.g. `~/temperature-monitor`), then:

```bash
cd ~/temperature-monitor/docker
sudo docker compose build
sudo docker compose up -d
sudo docker compose ps          # both services "running"
sudo docker compose logs monitor
```

Make sure `data/temperature_log` contains the latest history **before**
starting (copy it from the old SD/Mac) — the container appends to it.

For the daily Pushover status: `cp .env.example .env`, fill in your Pushover
token + user key (both from your pushover.net dashboard). Without `.env`
everything else still works; `send_status.sh` then just logs a reminder.

## Verify

```bash
# sensor readable inside a container with full service config:
sudo docker compose run --rm monitor /usr/local/bin/pcsensor
# one manual log entry:
sudo docker compose run --rm monitor /app/log_temperature.sh && tail -2 ../data/temperature_log
# one manual render:
sudo docker compose run --rm monitor /app/update_website.sh
sudo docker compose exec caddy ls -l /srv/webroot
# one manual Pushover push (needs .env credentials):
sudo docker compose run --rm monitor /app/send_status.sh
# the page (from the Pi or from the LAN):
curl -fsS http://<pi-ip>/ | head -30
# the public URL of the site (the tunnel route "web"):
sudo docker compose exec tunnel portable-opentunnel url --dir /state web
# the page through the public internet (full path via the relay):
curl -fsS https://web.<tunnel-id>.opentunnel.xyz/ | head -30
```

Scheduled jobs are visible in the logs: `sudo docker compose logs monitor`
shows every run; the log file grows every 15 min, the page refreshes hourly.

## Differences from the old bare-metal setup

| Old | Docker |
|---|---|
| system crontab, jobs in `$HOME` | supercronic in container, jobs at `/app/*`, cwd `/data` |
| log at `~/temperature_log` | `<repo>/data/temperature_log` (bind mount) |
| site written to `/usr/share/caddy` | shared volume `webroot` → `/srv/webroot` |
| setuid-root `pcsensor` | non-root container + host udev group `temper` |
| svg in `$HOME` (deleted after) | svg in `/tmp` (data dir stays pristine) |
| Pushover daily status | reintroduced (daily status only); credentials via gitignored `docker/.env` — never hardcoded |
| ddclient on host | **dropped** (part of the old direct-exposure architecture) |
| caddy 2.6.2 on host, ports 80/443, TLS | official caddy image on :80 behind a portable-opentunnel tunnel (public HTTPS, random tunnel URL) |
| TZ/locale as host state | pinned in image: `TZ=Europe/Vienna`, generated `de_DE.UTF-8` |

## Fresh-install (reflash) checklist

1. Flash Raspberry Pi OS (64-bit Lite), boot, get network + SSH.
2. `sudo apt update && sudo apt full-upgrade`
3. Host prerequisites (docker + udev rule) — commands above.
4. Copy this repo to the Pi: `rsync -a ~/git/temperature-monitor/ user@pi:temperature-monitor/`
5. Restore the **latest** `temperature_log` into `data/` (re-copy from the
   old SD right before wiping it — the Pi keeps logging until then).
6. `cd temperature-monitor/docker && sudo docker compose up -d --build`
7. Verify (section above). Done — the appliance is now: repo + docker.

Reboot survival is by design: docker starts on boot and both services have
`restart: unless-stopped`; the USB device rule re-applies at enumeration, so
a changed device number after reboot/replug is fine.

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
  an unrelated random-name URL — always pass the route name (`web`).
- **Page unreachable through the tunnel after caddy was recreated**:
  the tunnel forwards to `caddy:80` by compose DNS; restart the tunnel once
  (`sudo docker compose restart tunnel`) if the public URL stops responding
  after caddy was rebuilt/recreated.
- **SSH is not covered by the tunnel**: OpenTunnel routes speak TLS from the
  visitor side, so raw SSH cannot ride them. Remote administration needs its
  own mechanism (e.g. Tailscale, or a reverse SSH tunnel to a host you
  control) — decide separately.
