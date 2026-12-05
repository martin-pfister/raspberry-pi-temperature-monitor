# TEMPer USB temperature monitor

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

## Quick start

See **[docker/README.md](docker/README.md)** for the full guide (Docker
install, USB udev rule, compose up, verification, troubleshooting). Short
version:

```bash
curl -fsSL https://get.docker.com | sudo sh
sudo groupadd -g 3000 temper
echo 'SUBSYSTEMS=="usb", ACTION=="add", ATTRS{idVendor}=="0c45", ATTRS{idProduct}=="7401", MODE="0660", GROUP="temper"' \
  | sudo tee /etc/udev/rules.d/99-tempsensor.rules
sudo udevadm control --reload && sudo udevadm trigger --action=add --attr-match=idVendor=0c45 --attr-match=idProduct=7401
cd docker && sudo docker compose up -d --build
```

## Layout

```
docker/compose.yml     the stack: monitor + caddy, shared webroot volume
docker/monitor/        the sensor/render/push container (Dockerfile, crontab, scripts)
docker/.env.example    template for Pushover credentials (gitignored .env)
data/                  temperature_log lives here (created on first run, gitignored)
```
