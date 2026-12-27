#!/usr/bin/env bash
set -euo pipefail
version=${1#v}
mkdir -p assets image/state/data
cp dist/*.{deb,rpm,tar.gz} assets/
(cd assets && sha256sum -c ../dist/checksums.txt)
for arch in amd64 arm64; do
  mkdir -p "image/$arch"
  for tool in deviceplane dp-agent dpctl; do
    base="${tool}_${version}_linux_${arch}"
    for ext in deb rpm tar.gz; do test -s "assets/$base.$ext"; done
    test "$(dpkg-deb -f "assets/$base.deb" Architecture)" = "$arch"
    test "$(dpkg-deb -f "assets/$base.deb" Package)" = "$tool"
    tar -xOf "assets/$base.tar.gz" "$tool" > "image/$arch/$tool"
    chmod 755 "image/$arch/$tool"
    go version -m "image/$arch/$tool" | grep -F "GOARCH=$arch"
  done
done
image/amd64/dpctl plan examples/host-plan.json >/dev/null
SYFT_CHECK_FOR_APP_UPDATE=false syft dir:image --source-name deviceplane --source-version "$version" -o spdx-json=assets/sbom.spdx.json
rm image/{amd64,arm64}/{dp-agent,dpctl}
touch image/state/data/.keep
(cd assets && sha256sum *.deb *.rpm *.tar.gz sbom.spdx.json >checksums.txt)
