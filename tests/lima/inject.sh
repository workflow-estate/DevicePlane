#!/bin/sh
set -eu
name=${0##*/}
test "$(readlink /proc/$PPID/exe)" = /root/dp-test/dp-agent
"/root/dp-test/$name" "$@"
if [ -f "/run/crash-$name" ]; then
    rm "/run/crash-$name"
    kill -KILL "$PPID"
elif [ "$name" = rmmod ] && [ -f /run/cut ]; then
    test ! -e /sys/module/dp_fixture
    touch /run/dp-power-cut
    sleep 120
    exit 1
fi
