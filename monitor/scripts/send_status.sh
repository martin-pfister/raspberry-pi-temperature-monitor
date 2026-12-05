#!/bin/bash
# Daily Pushover status push. Credentials and language come from the
# gitignored .env (PUSHOVER_TOKEN/PUSHOVER_USER, WEBSITE_LANG); the link
# attached to the push is TUNNEL_URL (written by setup.sh after first start).
sleep 15   # let the 8:00 log_temperature run finish with the USB sensor first

if [ -z "${PUSHOVER_TOKEN}" ] || [ -z "${PUSHOVER_USER}" ]; then
    echo "PUSHOVER_TOKEN/PUSHOVER_USER not set — copy .env.example to .env or run ./setup.sh"
    exit 0
fi

T="$(/usr/local/bin/pcsensor-celsius)"
if [ -n "$T" ]; then
    if [ "${WEBSITE_LANG:-de}" = "en" ]; then
        MESSAGE="Current temperature: ${T}°C"
    else
        MESSAGE="Aktuelle Temperatur: ${T}°C"
    fi
else
    if [ "${WEBSITE_LANG:-de}" = "en" ]; then
        MESSAGE="Sensor unreachable!"
    else
        MESSAGE="Sensor nicht erreichbar!"
    fi
fi

ARGS=()
[ -n "$TUNNEL_URL" ] && ARGS+=(--form-string "url=$TUNNEL_URL")

curl -s \
  --form-string "token=${PUSHOVER_TOKEN}" \
  --form-string "user=${PUSHOVER_USER}" \
  --form-string "message=${MESSAGE}" \
  "${ARGS[@]}" \
  https://api.pushover.net/1/messages.json
echo
