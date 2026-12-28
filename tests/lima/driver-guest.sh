#!/bin/bash
# Invoked only by driver_recovery.py inside a new guest.
set -euo pipefail
cd /root/dp-test
test "$(uname -m)" = aarch64
test "$(cat /proc/sys/kernel/modules_disabled)" = 0
mods=/lib/modules/$(uname -r)
old=$mods/extra/dp_fixture.ko
version=/sys/module/dp_fixture/version
boot=/proc/sys/kernel/random/boot_id

build() {
    umask 077
    mkdir cache
    openssl genpkey -algorithm ED25519 -out key.pem
    openssl pkey -in key.pem -pubout -out pub.pem
    for v in 1 2 3; do
        mkdir "build$v"
        cp Makefile dp_fixture.c "build$v/"
        make -s -C "$mods/build" M="$PWD/build$v" DP_VERSION="$v" CONFIG_DEBUG_INFO_BTF_MODULES= modules
        ko=build$v/dp_fixture.ko
        test "$(modinfo -F version "$ko")" = "$v"
        if [[ $v == 1 ]]; then
            install -D -m644 "$ko" "$old"
            depmod -a
            continue
        fi
        digest=$(sha256sum "$ko" | cut -d' ' -f1)
        cp "$ko" "cache/$digest"
        cat >plan.json <<JSON
{"targets":[],"bundle":{"module":"dp_fixture","model":"fixture",
"from":{"firmware":"1","driver":"1"},"to":{"firmware":"1","driver":"$v"},
"order":["driver"],"artifacts":{"driver":{"url":"https://example.invalid/test.ko",
"size":$(stat -c %s "$ko"),"sha256":"$digest"}}}}
JSON
        ./dpctl sign plan.json key.pem >"v$v.json"
    done
    rm key.pem
}

agent() {
    local v=$1
    shift
    ./dp-agent driver -module dp_fixture -model fixture -trust-key pub.pem \
        -cache "$PWD/cache" -plan "v$v.json" "$@"
}
recover() { ./dp-agent recover -trust-key pub.pem "$@"; }
phase() { ./dp-agent journal | grep '"phase"' | tail -1 | grep -F "\"$1\""; }
reject() {
    local reason=$1
    shift
    if "$@" >rejection 2>&1; then echo "Unexpected success: $*"; exit 1; fi
    grep -F "$reason" rejection || { cat rejection; exit 1; }
}
crash() {
    touch "/run/crash-$1"
    local rc=0
    agent 2 -apply || rc=$?
    test "$rc" = 137
}
reset_fixture() {
    ./rmmod dp_fixture
    ./insmod "$old"
    test "$(cat "$version")" = 1
}

if [[ $1 == reboot ]]; then
    test "$(cat boot-id)" != "$(cat "$boot")"
    phase before:rmmod
    reject "no restorable same-boot transaction" recover -restore-driver
    test ! -e "$version"
    ./insmod "$old"
    recover >recovery.json
    phase source-confirmed
    test "$(cat "$version")" = 1
    echo "PASS: previous-boot backup rejected and installed v1 confirmed"
    exit 0
fi

test "$1" = first
test ! -e "$old"
test ! -e "$version"
test "$(readlink /proc/self/ns/mnt)" != "$(readlink /proc/1/ns/mnt)"
cat "$boot" >boot-id
build
./fixturemanager &
manager=$!
while [ ! -s ./dp-fixture.env ]; do kill -0 "$manager"; sleep 1; done
. ./dp-fixture.env
# Shadow only this process tree's kmod entry points. Keep the real kmod binary.
mkdir tools
ln -s /usr/bin/kmod insmod
ln -s /usr/bin/kmod rmmod
ln -s /usr/bin/kmod tools/modinfo
for name in insmod rmmod; do install -m755 inject.sh "tools/$name"; done
mount --bind "$PWD/tools" /usr/sbin
./insmod "$old"
agent 2 | grep -F '"status":"ready"'
test "$(cat "$version")" = 1
if agent 3 -apply; then exit 1; fi
phase rolled-back
test "$(cat "$version")" = 1
echo "PASS: rejected v3 and rolled back to v1"

crash rmmod
phase before:rmmod
test ! -e "$version"
reject "unfinished host transaction" agent 2 -apply
reject "module missing" recover
recover -restore-driver >recovery.json
phase rolled-back
test "$(cat "$version")" = 1
echo "PASS: same-boot recovery after removal"

crash insmod
phase before:insmod:candidate.ko
test "$(cat "$version")" = 2
recover >recovery.json
phase updated
echo "PASS: reconciled v2 after insertion crash"

reset_fixture
agent 2 -apply
phase updated
test "$(cat "$version")" = 2
echo "PASS: signed v1 to v2 upgrade"

reset_fixture
sync
touch /run/cut
agent 2 -apply
exit 1
