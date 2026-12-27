#!/usr/bin/env bash
set -euo pipefail
dest=$1
mkdir -p "$dest"
fetch() {
  curl -fLsS --retry 3 "https://github.com/$1/releases/download/$2/$3" -o "$dest/$3"
  echo "$4  $dest/$3" | sha256sum -c -
}
fetch goreleaser/goreleaser v2.20.7 goreleaser_Linux_x86_64.tar.gz 64e922d54505a8ac65e01b8d494833092c28310c49f4601a41a9d5bc7cda8553
tar -xzf "$dest/goreleaser_Linux_x86_64.tar.gz" -C "$dest" goreleaser
fetch anchore/syft v1.58.0 syft_1.58.0_linux_amd64.tar.gz 8bf6b1b9f1cd0b9eaca595f8f4b45f5d2815850a5b0f78d31fac0023772d24e8
tar -xzf "$dest/syft_1.58.0_linux_amd64.tar.gz" -C "$dest" syft
fetch sigstore/cosign v3.1.7 cosign-linux-amd64 51c91de4d1a42872db0067b48518175e8cb08f6c1d53c21bdc8cb1c552f53afe
install -m755 "$dest/cosign-linux-amd64" "$dest/cosign"
