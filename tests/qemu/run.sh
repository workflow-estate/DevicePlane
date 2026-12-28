#!/usr/bin/env bash
# Build and boot a disposable x86-64 Linux guest. Never load host modules.
set -euo pipefail
cd "$(dirname "$0")/../.."
KREL=${KREL:-$(uname -r)}
KERNEL=${KERNEL:-/boot/vmlinuz-$KREL}
MODDIR=${MODDIR:-/lib/modules/$KREL}
KDIR=${KDIR:-$MODDIR/build}
[[ -r "$KERNEL" && -r "$KDIR/Makefile" && -d "$MODDIR/kernel" ]] || {
  echo "Provide a readable KERNEL, KDIR, MODDIR and matching KREL" >&2; exit 1;
}
for tool in go make gcc openssl python3 cpio busybox kmod depmod modinfo mkfs.ext4 qemu-system-x86_64; do
  command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done
[[ $(uname -m) == x86_64 && $KREL =~ ^[a-zA-Z0-9._+-]+$ && $KREL != .. && $KREL != . ]] || exit 1
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
root=$work/root
mods=$root/lib/modules/$KREL
mkdir -p "$root"/{bin,usr/sbin,real,proc,sys,dev,tmp,run,var/lib,cache} "$mods/extra"
chmod 700 "$root/cache"
cp "$(command -v busybox)" "$root/bin/busybox"
ln -s busybox "$root/bin/sh"
cp "$(command -v kmod)" "$root/bin/kmod"
for name in insmod rmmod; do
  ln -s /bin/kmod "$root/real/$name"
  install -m755 tests/qemu/inject.sh "$root/usr/sbin/$name"
done
ln -s /bin/kmod "$root/usr/sbin/modinfo"
for exe in "$root/bin/kmod" "$root/bin/busybox"; do
  while read -r lib; do
    install -D -m755 "$lib" "$root$lib"
  done < <(ldd "$exe" 2>/dev/null | awk '/=> \//{print $3} $1 ~ /^\//{print $1}')
done
install -m755 tests/qemu/init.sh "$root/init"
CGO_ENABLED=0 go build -o "$root/bin/dp-agent" ./cmd/dp-agent
CGO_ENABLED=0 go build -o "$root/bin/fixturemanager" ./tests/fixturemanager
go build -o "$work/dpctl" ./cmd/dpctl
openssl genpkey -algorithm ED25519 -out "$work/key.pem"
openssl pkey -in "$work/key.pem" -pubout -out "$root/pub.pem"
for v in 1 2 3; do
  build=$work/build$v
  mkdir "$build"
  cp tests/qemu/{Makefile,dp_fixture.c} "$build/"
  make -s -C "$KDIR" M="$build" DP_VERSION="$v" CONFIG_DEBUG_INFO_BTF_MODULES= modules
  ko=$build/dp_fixture.ko
  [[ $(modinfo -F vermagic "$ko") == "$KREL "* ]]
  if [[ $v == 1 ]]; then
    cp "$ko" "$mods/extra/"
    continue
  fi
  digest=$(sha256sum "$ko" | cut -d' ' -f1)
  cp "$ko" "$root/cache/$digest"
  cat >"$work/plan.json" <<JSON
{"targets":[],"bundle":{"module":"dp_fixture","model":"fixture",
"from":{"firmware":"1","driver":"1"},"to":{"firmware":"1","driver":"$v"},
"order":["driver"],"artifacts":{"driver":{"url":"https://example.invalid/test.ko",
"size":$(stat -c %s "$ko"),"sha256":"$digest"}}}}
JSON
  "$work/dpctl" sign "$work/plan.json" "$work/key.pem" >"$root/v$v.json"
done
cp "$MODDIR"/modules.builtin* "$mods/"
touch "$mods/modules.order"
# Debian cloud kernels have virtio-pci and ext4 built in.
for module in "$MODDIR"/kernel/drivers/block/virtio_blk.ko*; do
  if [[ -f "$module" ]]; then cp "$module" "$mods/extra/"; fi
done
depmod -b "$root" "$KREL"
(cd "$root"; find . -print0 | cpio --quiet --null -o -H newc --owner=0:0) >"$work/initrd"
truncate -s 96M "$work/state.raw"
mkfs.ext4 -q -F "$work/state.raw"
args=(-machine pc,accel=tcg -cpu max -m 512M -smp 2 -nodefaults -no-reboot
  -display none -monitor none -nic none -serial stdio -kernel "$KERNEL" -initrd "$work/initrd"
  -drive "if=virtio,format=raw,file=$work/state.raw,cache=writethrough")
if [[ -n ${QEMU_DATA:-} ]]; then args+=(-L "$QEMU_DATA"); fi
if [[ -n ${BIOS:-} ]]; then args+=(-bios "$BIOS"); fi
python3 tests/qemu/boot.py qemu-system-x86_64 "${args[@]}"
