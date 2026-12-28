#!/bin/sh
set -eu
[ "$$" = 1 ] || exit 1
export PATH=/usr/sbin:/bin
/bin/busybox --install -s /bin
mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev
exec </dev/console >/dev/console 2>&1
trap 'echo DP_TEST_FAIL; poweroff -f' EXIT
grep -q 'dp_test=' /proc/cmdline
touch /run/dp-guest
for ko in /lib/modules/*/extra/virtio_blk.ko*; do
    if [ -f "$ko" ]; then /real/insmod "$ko"; fi
done
sleep 1
mount -t ext4 /dev/vda /var/lib
old=/lib/modules/$(uname -r)/extra/dp_fixture.ko
version=/sys/module/dp_fixture/version
agent() {
    v=$1
    shift
    /bin/dp-agent driver -module dp_fixture -model fixture -trust-key /pub.pem -cache /cache -plan "/v$v.json" "$@"
}
recover() { /bin/dp-agent recover -trust-key /pub.pem "$@"; }
expect_error() { if "$@"; then echo "Unexpected success: $*"; exit 1; fi; }
expect_reason() {
    reason=$1
    shift
    if "$@" >/tmp/rejection 2>&1; then echo "Unexpected success: $*"; exit 1; fi
    grep -F "$reason" /tmp/rejection || { cat /tmp/rejection; exit 1; }
}
phase() { /bin/dp-agent journal | grep '"phase"' | tail -1 | grep -F "\"$1\""; }

if grep -q dp_test=second /proc/cmdline; then
    phase before:rmmod
    expect_reason "no restorable same-boot transaction" recover -restore-driver
    test ! -e "$version"
    /real/insmod "$old"
    recover >/tmp/out
    phase source-confirmed
    sync
    echo DP_REBOOT_PASS
    sleep 120
    exit 1
fi

/real/insmod "$old"
ip link set lo up
/bin/fixturemanager &
manager=$!
while [ ! -s ./dp-fixture.env ]; do kill -0 "$manager"; sleep 1; done
. ./dp-fixture.env
test "$(cat "$version")" = 1
agent 2 > /tmp/preflight
grep -F '"status":"ready"' /tmp/preflight
test "$(cat "$version")" = 1
expect_error agent 3 -apply
phase rolled-back
test "$(cat "$version")" = 1
echo DP_ROLLBACK_PASS

touch /run/crash-rmmod
expect_error agent 2 -apply
phase before:rmmod
test ! -e "$version"
expect_reason "unfinished host transaction" agent 2 -apply
expect_reason "module missing" recover
recover -restore-driver >/tmp/out
phase rolled-back
test "$(cat "$version")" = 1
echo DP_RESTORE_PASS

touch /run/crash-insmod
expect_error agent 2 -apply
phase before:insmod:candidate.ko
test "$(cat "$version")" = 2
recover >/tmp/out
phase updated
echo DP_RECONCILE_PASS

/real/rmmod dp_fixture
/real/insmod "$old"
agent 2 -apply
phase updated
test "$(cat "$version")" = 2
echo DP_UPDATE_PASS

/real/rmmod dp_fixture
/real/insmod "$old"
touch /run/cut
agent 2 -apply
exit 1
