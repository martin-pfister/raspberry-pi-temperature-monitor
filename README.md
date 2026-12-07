# Raspberry Pi temperature monitor

Turns a Raspberry Pi and a TEMPer USB stick into a small temperature monitor:

- a web page with the current temperature and a chart of the last 7 days
- a log file with one reading every 15 minutes, kept forever
- an optional daily status message at 08:00 via [Pushover](https://pushover.net)
- optional public access to the page (and to SSH) through an
  [OpenTunnel](https://opentunnel.xyz) tunnel, which works without port
  forwarding

It runs as two Docker containers: the monitor, a single Go program with no
dependencies outside the standard library, and the tunnel. It survives
reboots and writes very little to the SD card.

## Supported sensors

Metal TEMPer sticks. The plastic TEMPer2 and TEMPerHUM models are not
supported.

| USB ID      | Firmware                                  |
| ----------- | ----------------------------------------- |
| `0c45:7401` | `TEMPerF1.2`, `TEMPerF1.4`, `TEMPer1F1.`  |
| `413d:2107` | `TEMPerGold_V3.1`                         |
| `1a86:e025` | `TEMPerGold_V3.3`, `TEMPerGold_V3.4`      |
| `3553:a001` | `TEMPerGold_V3.5`                         |

A stick with unknown firmware is rejected with an error showing its
firmware string.

## Setup

On a Raspberry Pi with Raspberry Pi OS (64-bit Lite works fine), plug in the
sensor, then:

```bash
git clone https://github.com/martin-pfister/raspberry-pi-temperature-monitor.git
cd raspberry-pi-temperature-monitor
./setup.sh
```

The script asks a few questions and can be run again at any time. It:

- installs Docker if needed
- gives the container access to the sensor (a `temper` group and a udev rule)
- asks for the page title, language (`de` or `en`), time zone, whether to
  expose SSH through the tunnel, and your Pushover keys (optional)
- starts everything and calibrates the sensor against a reference
  thermometer
- prints the public URLs

The page is then at `http://<pi-address>/` on your network and at
`https://temperature.<tunnel-id>.opentunnel.xyz/` from anywhere.

To change settings later, edit `.env` (see `.env.example` for all options)
and run `sudo docker compose up -d`.

## Checking that it works

```bash
sudo docker compose ps                                       # both containers up
sudo docker compose exec monitor /app/monitor read --verbose # read the sensor once
sudo docker compose exec monitor /app/monitor push           # send a test push
sudo docker compose logs -f monitor                          # what it is doing
tail data/temperature_log                                    # one line per 15 minutes
```

## SSH through the tunnel (optional)

If you enabled it in `setup.sh` (`SSH_ROUTE` in `.env`), the Pi's SSH server
is reachable at `ssh.<tunnel-id>.opentunnel.xyz`, wrapped in TLS. On the
computer you connect from, add this to `~/.ssh/config`:

```
Host my-pi
    HostName ssh.<tunnel-id>.opentunnel.xyz
    Port 443
    User <your-pi-user>
    ProxyCommand openssl s_client -quiet -connect %h:%p -servername %h
```

Then connect with `ssh my-pi`. `openssl` comes with macOS and practically
every Linux.

This exposes the Pi's SSH server to the internet, so use key-only
authentication.

## How it works

Every minute the monitor reads the sensor through `/dev/hidrawN` and keeps
the reading in memory. At :00, :15, :30 and :45 it appends that reading to
`data/temperature_log`, for example `2026-12-07 14:15+01:00 21.37`. The page
shows the current reading and the 15-minute values of the last 7 days. If
the sensor stops answering, the page says so and keeps showing the last
value.

The container is neither privileged nor root. It gets the sensor through:

- a udev rule on the host that gives the sensor's device node to the
  `temper` group:
  `/etc/udev/rules.d/99-tempsensor.rules`
- the host's `/dev` mounted into the container, so a replugged sensor is
  found without a restart
- a device cgroup rule that allows only hidraw devices (major 242 on
  Raspberry Pi OS; set `HIDRAW_MAJOR` in `.env` if yours differs)

The tunnel container only makes outgoing connections. Its identity, and so
its URLs, is kept in `data/tunnel-state/`.

## Files and data

```
compose.yml     the two containers
setup.sh        interactive setup
.env.example    all settings, copied to .env (not in git)
monitor/        the Go program and its Dockerfile
data/           temperature_log and tunnel-state/ (not in git)
```

Back up `data/`: `temperature_log` holds the whole history, and keeping
`tunnel-state/` keeps your public URLs the same.

## Updating

```bash
git pull
sudo docker compose up -d --build monitor
```

## Troubleshooting

- **"no supported TEMPer sensor found":** check `lsusb` and
  `ls /dev/hidraw*`, replug the stick.
- **Permission denied on `/dev/hidrawN`:** `ls -l /dev/hidraw*` should show
  `root temper` with `crw-rw----`. Run
  `sudo udevadm trigger --action=add --subsystem-match=hidraw`.
- **"unknown firmware":** your stick isn't in the table above. Please open
  an issue with the firmware string from the error.
- **Push fails:** `{"token":"invalid"}` means the app token is wrong,
  `{"user":"invalid"}` the user key. A start after 08:00 sends the first
  push the next day.
- **Recalibrate:** run `./setup.sh` again, or set `SENSOR_OFFSET` in `.env`
  to *reference − raw*, using the value from
  `sudo docker compose exec monitor /app/monitor read --raw`.

## Development

```bash
cd monitor
go test ./...
```

## License

MIT, see [LICENSE](LICENSE). The bundled
[uPlot](https://github.com/leeoniya/uPlot) chart library (MIT, Leon
Sorokin) is in `monitor/site/web/static/`. The sensor protocol follows
[ccwienk/temper](https://github.com/ccwienk/temper) (MIT, Pham Urwen).
