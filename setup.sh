#!/usr/bin/env bash
#
# Interactive setup for the temperature monitor.
#
# Run this on the Pi (or any Debian-ish Linux box) from inside the repo:
#     ./setup.sh
#
# It is idempotent — safe to re-run; existing values are offered as defaults
# (including the SSH question, which defaults to the current .env state).
# The script itself speaks English; it asks which language the WEBSITE and
# the daily push should use (de/en — this also selects the weekday labels
# in the chart).
#
# What it does:
#   1. installs Docker if it is missing
#   2. sets up hidraw access for the TEMPer sensor (fixed-GID group + udev rule)
#   3. writes .env from your answers (title, language, time zone, Pushover)
#   4. builds and starts the compose stack
#   5. calibrates the sensor against a reference thermometer
#   6. prints the public web/SSH URLs and the SSH client config snippet

set -euo pipefail

cd "$(dirname "$0")"

warn() { echo "WARNING: $*" >&2; }

# tolerant .env reader: KEY=VALUE lines (values may contain spaces)
read_env() {
    [ -f .env ] || return 0
    while IFS='=' read -r k v; do
        case "$k" in ''|\#*|[[:space:]]*) continue ;; esac
        export "$k=$v" 2>/dev/null || true
    done < .env
}

ask() { # ask "prompt" [default] — answer lands in $ANSWER
    local p="$1" d="${2:-}" r=""
    read -r -p "$p${d:+ [$d]}: " r
    ANSWER="${r:-$d}"
}

ask_yn() { # ask_yn "prompt" [y|n] — empty takes the default; returns 0 on yes
    local p="$1" d="${2:-y}" r=""
    read -r -p "$p [y/n, default $d]: " r
    r="${r:-$d}"
    [[ "$r" =~ ^[Yy] ]]
}

# --- 1. Docker ------------------------------------------------------------
if ! command -v docker >/dev/null 2>&1; then
    echo "## Docker is not installed — installing via get.docker.com"
    curl -fsSL https://get.docker.com | sudo sh
fi
if ! sudo docker compose version >/dev/null 2>&1; then
    echo "ERROR: the Docker compose plugin is missing." >&2
    exit 1
fi
echo "## Docker: $(sudo docker --version)"

# --- 2. hidraw access for the TEMPer sensor ---------------------------------
GID="${TEMPER_GID:-3000}"
if ! getent group temper >/dev/null; then
    sudo groupadd -g "$GID" temper
    echo "## created group temper (GID $GID)"
fi
RULE=/etc/udev/rules.d/99-tempsensor.rules
# every USB ID the monitor can read (monitor/temper/temper.go)
SENSOR_IDS="0c45:7401 413d:2107 1a86:e025 3553:a001"
NEW_RULE=$(for ID in $SENSOR_IDS; do
    printf 'SUBSYSTEM=="hidraw", ATTRS{idVendor}=="%s", ATTRS{idProduct}=="%s", MODE="0660", GROUP="temper"\n' "${ID%%:*}" "${ID##*:}"
done)
if [ "$(cat "$RULE" 2>/dev/null)" != "$NEW_RULE" ]; then
    echo "$NEW_RULE" | sudo tee "$RULE" >/dev/null
    sudo udevadm control --reload
    sudo udevadm trigger --action=add --subsystem-match=hidraw 2>/dev/null || true
    echo "## installed $RULE (hidraw rule for $SENSOR_IDS)"
fi
HIDRAW_MAJOR=$(grep -E '\bhidraw$' /proc/devices | awk '{print $1}' | head -1)
if [ -n "$HIDRAW_MAJOR" ]; then
    echo "## hidraw major on this kernel: $HIDRAW_MAJOR"
    if [ "$HIDRAW_MAJOR" != "242" ]; then
        warn "hidraw major differs from the compose default (242) — HIDRAW_MAJOR=$HIDRAW_MAJOR goes into .env"
    fi
else
    warn "no hidraw major found in /proc/devices — the sensor needs its HID driver bound"
fi
if [ -d /sys/bus/usb/devices ]; then
    SENSOR_FOUND=""
    for D in /sys/bus/usb/devices/*/; do
        V=$(cat "$D/idVendor" 2>/dev/null || true); P=$(cat "$D/idProduct" 2>/dev/null || true)
        if [ -n "$V" ] && [[ " $SENSOR_IDS " == *" $V:$P "* ]]; then
            SENSOR_FOUND="${D%/}"
            break
        fi
    done
    if [ -n "$SENSOR_FOUND" ]; then
        echo "## TEMPer sensor present at $SENSOR_FOUND ($(cat "$SENSOR_FOUND/product" 2>/dev/null)); hidraw nodes:"
        ls -l /dev/hidraw* 2>/dev/null || warn "no /dev/hidraw* nodes — the sensor's HID driver may be detached (replug or udevadm trigger)"
    else
        warn "no supported TEMPer sensor ($SENSOR_IDS) found on USB — plug it in, then re-run ./setup.sh."
    fi
fi

# --- 3. .env ----------------------------------------------------------------
read_env
SITE_TITLE="${SITE_TITLE:-Temperatur}"
WEBSITE_LANG="${WEBSITE_LANG:-de}"
TZ="${TZ:-Europe/Vienna}"
PUSHOVER_TOKEN="${PUSHOVER_TOKEN:-}"
PUSHOVER_USER="${PUSHOVER_USER:-}"
SENSOR_OFFSET="${SENSOR_OFFSET:-}"
TUNNEL_URL="${TUNNEL_URL:-}"
SSH_ROUTE="${SSH_ROUTE:-}"

echo
echo "## Questions (press enter to accept the default)"
ask "Title shown on the website (e.g. the location's name)" "$SITE_TITLE"
SITE_TITLE="$ANSWER"
while :; do
    ask "Language for the website and the daily push (de/en)" "$WEBSITE_LANG"
    WEBSITE_LANG="$ANSWER"
    [ "$WEBSITE_LANG" = "de" ] || [ "$WEBSITE_LANG" = "en" ] && break
    echo "Please answer de or en."
done
ask "Time zone (log timestamps and the daily push time)" "$TZ"
TZ="$ANSWER"

echo
# default = the current state: yes when SSH_ROUTE is already set in .env
SSH_DEFAULT="n"
if [ -n "$SSH_ROUTE" ]; then
    SSH_DEFAULT="y"
fi
if ask_yn "Expose the Pi's SSH through the public tunnel? (TLS-wrapped; see README)" "$SSH_DEFAULT"; then
    SSH_ROUTE="ssh=host.docker.internal:22"
else
    SSH_ROUTE=""
fi

echo
if ask_yn "Use Pushover for the daily status push?" "y"; then
    if [ -n "$PUSHOVER_TOKEN" ] && [ -n "$PUSHOVER_USER" ]; then
        if ask_yn "Keep the existing Pushover credentials?" "y"; then
            :   # keep silently — never echo secrets back
        else
            read -r -s -p "Pushover application token: " PUSHOVER_TOKEN; echo
            read -r -s -p "Pushover user key: " PUSHOVER_USER; echo
        fi
    else
        read -r -s -p "Pushover application token: " PUSHOVER_TOKEN; echo
        read -r -s -p "Pushover user key: " PUSHOVER_USER; echo
    fi
fi

cat > .env <<EOF
# written by setup.sh on $(date '+%Y-%m-%d %H:%M') — edit freely, re-run ./setup.sh anytime

# website
SITE_TITLE=$SITE_TITLE
WEBSITE_LANG=$WEBSITE_LANG
TZ=$TZ

# sensor calibration: offset in degC added to the raw reading (displayed = raw + offset)
SENSOR_OFFSET=${SENSOR_OFFSET:-0}

# pushover (daily status push)
PUSHOVER_TOKEN=$PUSHOVER_TOKEN
PUSHOVER_USER=$PUSHOVER_USER

# tunnel routes: "ssh=host.docker.internal:22" exposes the Pi's sshd
# through the public tunnel (TLS-wrapped SSH) — leave empty for web-only
SSH_ROUTE=$SSH_ROUTE

# public web URL — the link in the daily push; setup.sh fills this in
TUNNEL_URL=$TUNNEL_URL
EOF
# the hidraw major for the device cgroup rule — only when it differs from
# the compose default (242, Raspberry Pi OS)
if [ -n "$HIDRAW_MAJOR" ] && [ "$HIDRAW_MAJOR" != "242" ]; then
    printf '\n# hidraw device major on this kernel (compose default: 242)\nHIDRAW_MAJOR=%s\n' "$HIDRAW_MAJOR" >> .env
fi
chmod 0600 .env
echo "## wrote .env (mode 0600)"

# --- 4. build + start --------------------------------------------------------
mkdir -p data/tunnel-state
# the tunnel image runs as its own non-root user ("ot") — resolve its uid:gid
# from the image and hand it the state directory
if ! sudo docker image inspect ghcr.io/martin-pfister/portable-opentunnel:latest >/dev/null 2>&1; then
    sudo docker pull ghcr.io/martin-pfister/portable-opentunnel:latest >/dev/null
fi
sudo docker create --name ot-passwd-tmp ghcr.io/martin-pfister/portable-opentunnel:latest >/dev/null 2>&1 || true
OTIDS=$(sudo docker cp ot-passwd-tmp:/etc/passwd - 2>/dev/null | tar -xO 2>/dev/null | awk -F: '$1=="ot"{print $3":"$4}')
sudo docker rm ot-passwd-tmp >/dev/null 2>&1 || true
if [ -n "$OTIDS" ]; then
    sudo chown "$OTIDS" data/tunnel-state
    echo "## tunnel state dir ready: data/tunnel-state (owner $OTIDS = the image's 'ot' user)"
else
    warn "could not resolve the tunnel image's user — if the tunnel container crash-loops, chown data/tunnel-state to its uid (see README troubleshooting)"
fi
echo "## building and starting the stack (this can take a few minutes)"
sudo docker compose up -d --build

# --- 5. calibration ----------------------------------------------------------
CALIBRATE=yes
if [ -n "$SENSOR_OFFSET" ] && [ "$SENSOR_OFFSET" != "0" ]; then
    if ask_yn "Existing calibration found (offset ${SENSOR_OFFSET}). Keep it?"; then
        CALIBRATE=no
    fi
fi
if [ "$CALIBRATE" = "yes" ]; then
    echo "## Calibration: the sensor is read raw; you supply the true value."
    RAW=$(sudo docker compose exec -T monitor /app/monitor read --raw 2>/dev/null || true)
    if [ -z "$RAW" ]; then
        warn "could not read the sensor — calibration skipped (offset stays ${SENSOR_OFFSET:-0})"
    else
        echo "The monitor's raw reading is: ${RAW}"
        ask "What does your reference thermometer show (degC)?" ""
        REF="$ANSWER"
        if [ -n "$REF" ]; then
            OFFSET=$(awk -v r="$REF" -v w="$RAW" 'BEGIN{printf "%.2f", r-w}')
            sed -i "s/^SENSOR_OFFSET=.*/SENSOR_OFFSET=$OFFSET/" .env
            sudo docker compose up -d >/dev/null   # recreate monitor with the new env
            sleep 2
            FINAL=$(sudo docker compose exec -T monitor /app/monitor read 2>/dev/null || true)
            echo "## offset $OFFSET applied — the monitor now reads: ${FINAL}"
        else
            echo "## no reference value given — calibration skipped"
        fi
    fi
fi

# --- 6. tunnel URLs -----------------------------------------------------------
echo "## waiting for the tunnel URL"
WEB_URL=""
for _ in $(seq 1 30); do
    WEB_URL=$(sudo docker compose exec tunnel portable-opentunnel url --dir /state temperature 2>/dev/null || true)
    [ -n "$WEB_URL" ] && break
    sleep 2
done
SSH_URL=$(sudo docker compose exec tunnel portable-opentunnel url --dir /state ssh 2>/dev/null || true)
if [ -n "$WEB_URL" ] && [ "$WEB_URL" != "$TUNNEL_URL" ]; then
    sed -i "s#^TUNNEL_URL=.*#TUNNEL_URL=$WEB_URL#" .env
    sudo docker compose up -d >/dev/null   # monitor picks up the push link
    echo "## wrote TUNNEL_URL=$WEB_URL"
fi

# --- 7. summary -----------------------------------------------------------------
LAN_IP=$(hostname -I 2>/dev/null | awk '{print $1}')
echo
echo "================= SETUP COMPLETE ================="
echo "Web (LAN):      http://${LAN_IP:-<pi-ip>}/"
[ -n "$WEB_URL" ] && echo "Web (public):   $WEB_URL"
if [ -n "$SSH_URL" ]; then
    echo "SSH (public):   $SSH_URL"
    echo
    echo "Add this to ~/.ssh/config on your computer:"
    echo
    echo "Host my-monitor"
    echo "    HostName ${SSH_URL#https://}"
    echo "    Port 443"
    echo "    User $(whoami)"
    echo "    ProxyCommand openssl s_client -quiet -connect %h:%p -servername %h"
fi
echo "=================================================="
echo "Logs:    sudo docker compose logs -f monitor"
echo "Re-run:  ./setup.sh (idempotent)"
