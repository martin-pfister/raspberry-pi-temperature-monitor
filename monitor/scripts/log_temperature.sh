#!/bin/bash
# Docker variant of the old ~/log_temperature.sh: appends to ./temperature_log
# (cwd is /data, the bind-mounted repo data/ dir) instead of ~/temperature_log.
T=$(/usr/local/bin/pcsensor-celsius)
# pcsensor exits 0 even when it cannot read the sensor -> skip empty reads
if [ -n "$T" ]; then
    echo "$(date +"%Y-%m-%d %H:%M") $T" >> temperature_log
fi
