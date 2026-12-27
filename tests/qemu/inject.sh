#!/bin/sh
# This wrapper only exists in the initramfs. The real kmod command runs first.
set -eu
test -f /run/dp-guest
grep -q dp_test=first /proc/cmdline
name=${0##*/}
"/real/$name" "$@"
if [ -f "/run/crash-$name" ]; then
    rm "/run/crash-$name"
    kill -KILL "$PPID"
elif [ "$name" = rmmod ] && [ -f /run/cut ]; then
    echo DP_POWER_CUT >/dev/console
    sleep 120
    exit 1
fi
