#!/usr/bin/env bash
set -euo pipefail
: "${TAG:?}" "${AGENT_IMAGE:?}" "${REVISION:?}"
[[ $TAG =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]
mkdir -p agent-image/{amd64,arm64}
for arch in amd64 arm64; do
  file="dp-agent_${TAG#v}_linux_${arch}.tar.gz"
  (cd assets && grep -F "  $file" checksums.txt | sha256sum -c -)
  tar -xOf "assets/$file" dp-agent > "agent-image/$arch/dp-agent"
  chmod 755 "agent-image/$arch/dp-agent"
  go version -m "agent-image/$arch/dp-agent" | grep -F "GOARCH=$arch"
done

docker buildx build --load -t dp-agent-test -f packaging/Dockerfile.agent agent-image
test "$(docker inspect --format '{{.Config.User}}' dp-agent-test)" = "65532:65532"
docker run --rm --network none --cap-drop ALL --read-only dp-agent-test | jq -e 'type == "array" and all(.[]; .provider == "pci")'

docker buildx build --platform linux/amd64,linux/arm64 --push \
  --label "org.opencontainers.image.source=$GITHUB_SERVER_URL/$GITHUB_REPOSITORY" \
  --label "org.opencontainers.image.revision=$REVISION" \
  --label "org.opencontainers.image.version=$TAG" \
  --label "org.opencontainers.image.title=dp-agent" \
  --metadata-file "$RUNNER_TEMP/agent.json" -t "$AGENT_IMAGE:$TAG" \
  -f packaging/Dockerfile.agent agent-image
digest=$(jq -er '."containerimage.digest"' "$RUNNER_TEMP/agent.json")
cosign sign --yes "$AGENT_IMAGE@$digest"
echo "digest=$digest" >> "$GITHUB_OUTPUT"
