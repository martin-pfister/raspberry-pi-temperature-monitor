#!/bin/bash
# Docker variant of the old ~/send_status.sh: daily Pushover status push.
# Credentials come from the environment (PUSHOVER_TOKEN, PUSHOVER_USER),
# injected by compose from the gitignored docker/.env — never hardcode them.
sleep 15   # let the 8:00 log_temperature run finish with the USB sensor first

if [ -z "${PUSHOVER_TOKEN}" ] || [ -z "${PUSHOVER_USER}" ]; then
    echo "PUSHOVER_TOKEN/PUSHOVER_USER not set — copy docker/.env.example to docker/.env"
    exit 0
fi

T="$(/usr/local/bin/pcsensor-celsius)"
if [ -n "$T" ]; then
    MESSAGE="Aktuelle Temperatur: ${T}°C"
else
    MESSAGE="Sensor nicht erreichbar!"
fi

ARGS=()
[ -n "$NOTIFY_URL" ] && ARGS+=(--form-string "url=$NOTIFY_URL")

curl -s \
  --form-string "token=${PUSHOVER_TOKEN}" \
  --form-string "user=${PUSHOVER_USER}" \
  --form-string "message=${MESSAGE}" \
  "${ARGS[@]}" \
  https://api.pushover.net/1/messages.json
echo
