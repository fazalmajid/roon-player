#!/bin/sh
# roon.sh - toggle RoonBridge exclusive access to xCORE USB Audio 2.0
# Usage: roon.sh on|off

ROON_SERVICE="roonbridge"
# If this daemontools service directory exists, svc is used instead of systemctl
ROON_SERVICE_DIR="/service/roonbridge"

start_service() {
    if [ -d "$ROON_SERVICE_DIR" ]; then
        sudo svc -u "$ROON_SERVICE_DIR"
    else
        sudo systemctl start "$ROON_SERVICE"
    fi
}

stop_service() {
    if [ -d "$ROON_SERVICE_DIR" ]; then
        sudo svc -d "$ROON_SERVICE_DIR"
        # svc -d returns immediately; wait for the DAC to be released
        n=0
        while [ "$n" -lt 10 ]; do
            case "$(sudo svstat "$ROON_SERVICE_DIR")" in
                *": down"*) return 0 ;;
            esac
            n=$((n + 1))
            sleep 1
        done
        echo "Warning: $ROON_SERVICE did not stop" >&2
    else
        sudo systemctl stop "$ROON_SERVICE"
    fi
}

xcore_id() {
    wpctl status | awk '/xCORE USB Audio 2\.0.*\[alsa\]/ { match($0, /[0-9]+/); print substr($0, RSTART, RLENGTH); exit }'
}

case "$1" in
  on)
    ID=$(xcore_id)
    if [ -z "$ID" ]; then
        echo "Error: xCORE USB Audio 2.0 not found" >&2
        exit 1
    fi
    wpctl set-profile "$ID" 0
    start_service
    echo "Roon mode: xCORE (id=$ID) set to off profile, RoonBridge started"
    ;;

  off)
    stop_service
    ID=$(xcore_id)
    if [ -z "$ID" ]; then
        echo "Error: xCORE USB Audio 2.0 not found" >&2
        exit 1
    fi
    wpctl set-profile "$ID" 1
    echo "PipeWire mode: xCORE (id=$ID) restored to analog-stereo, RoonBridge stopped"
    ;;

  *)
    echo "Usage: $0 {on|off}"
    exit 1
    ;;
esac
