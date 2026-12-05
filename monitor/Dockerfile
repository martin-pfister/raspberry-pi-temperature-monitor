# syntax=docker/dockerfile:1
# Temperature monitor: supercronic (cron) + pcsensor (TEMPer USB sensor)
# + gnuplot, in one container. Runs as non-root user 1000; USB access is
# granted by the HOST udev rule (group `temper`, see docker/README.md) plus
# group_add + device_cgroup_rules in compose.yml. Built for arm64 (Pi).
#
# Cron jobs run with cwd /data (= the repo's data/ dir) and write the site
# into the shared `webroot` volume (see compose.yml).

########## stage 1: build pcsensor, fetch supercronic ##########
FROM debian:trixie-slim AS builder
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
        gcc libc6-dev libusb-1.0-0-dev make curl ca-certificates \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY src/ ./
RUN make
# pinned supercronic (cron daemon for containers, logs jobs to stdout)
ARG SUPERCRONIC_VERSION=v0.2.52
ARG SUPERCRONIC_SHA256=24b5a952bd025cb4d49f900b9c68e3d7c525e155296b08457cb9bc6514be2a1d
RUN curl -fsSL -o /tmp/supercronic \
      "https://github.com/aptible/supercronic/releases/download/${SUPERCRONIC_VERSION}/supercronic-linux-arm64" \
 && echo "${SUPERCRONIC_SHA256}  /tmp/supercronic" | sha256sum -c - \
 && chmod 0755 /tmp/supercronic

########## stage 2: runtime ##########
FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
        gnuplot-nox locales tzdata libusb-1.0-0 bash curl ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 # de_DE + en_US locales — the weekday axis labels in gnuplot follow WEBSITE_LANG
 && sed -i 's/^# *de_DE.UTF-8 UTF-8/de_DE.UTF-8 UTF-8/; s/^# *en_US.UTF-8 UTF-8/en_US.UTF-8 UTF-8/' /etc/locale.gen \
 && locale-gen \
 # container user = uid 1000 to match the host user, so the bind-mounted
 # ../data directory (owner 1000) stays writable
 && useradd --uid 1000 --create-home --shell /usr/sbin/nologin logger
ENV LANG=de_DE.UTF-8 LC_ALL=de_DE.UTF-8 TZ=Europe/Vienna

COPY --from=builder /src/pcsensor    /usr/local/bin/pcsensor
COPY --from=builder /tmp/supercronic /usr/local/bin/supercronic
COPY scripts/ /app/
COPY crontab /app/crontab
# the wrapper lives in /usr/local/bin (as on the old box) — scripts call it there
COPY scripts/pcsensor-celsius /usr/local/bin/pcsensor-celsius
RUN chmod 0755 /app/*.sh /app/pcsensor-celsius /usr/local/bin/pcsensor-celsius /usr/local/bin/pcsensor /usr/local/bin/supercronic \
 && mkdir -p /data /srv/webroot \
 && chown logger:logger /data /srv/webroot

WORKDIR /data
USER logger
# plain CMD (no ENTRYPOINT), so manual one-offs are easy:
#   docker compose run --rm monitor /app/log_temperature.sh
CMD ["supercronic", "/app/crontab"]
