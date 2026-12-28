# Repository manager

DevicePlane requires this service on the [mTLS fleet server](DRIVER_FLEET.md).
Upgrade agents first. Older clients may still attempt direct upstream downloads.
Use a dedicated state file and a private mirror directory owned by one server.
Startup requires both -repositories and -fleet-trust-key. Configure at least
one source or restore a populated catalog. The explicit -simulate mode runs
only the development simulator and inventory API. It cannot run fleet jobs.

## Publish an HTTPS index

Use the existing offline release key trusted by the fleet. For example, with
two valid plans and jq, publish the following index beside the payloads.

```sh
dpctl sign driver-plan.json release.key > driver-signed.json
dpctl sign firmware-plan.json release.key > firmware-signed.json
jq -s 'map(.bundle)' driver-signed.json firmware-signed.json > index.json
```

Each index is a JSON array of signed SDK bundles, up to 4 MiB. Serve binaries
at the exact direct HTTPS URLs in those bundles on the same origin as the
index. Omit query strings, credentials and redirects. Use a dedicated origin
per trust boundary. The bearer token can access any path on that origin.
Native provider APIs require an adapter to publish this format. Validate
vendor provenance and compatibility before signing. DevicePlane verifies
the configured Ed25519 release signature, byte count and SHA-256 digest.

## Register sources

Create repositories.json on the server. Omit token_file for public sources.
Keep token files private and store only the raw token. The server reads them
on each poll. HTTPS uses system trust roots.

```json
{
  "directory": "/var/lib/deviceplane/repository",
  "interval_seconds": 900,
  "sources": [
    {"index": "https://packages.example.org/index.json",
     "token_file": "/etc/deviceplane/packages.token"}
  ]
}
```

Set DP_CA, DP_CERT and DP_KEY for the fleet server as documented in the
fleet guide. Bind to the private interface used by your agents.

```sh
deviceplane -fleet-trust-key /etc/deviceplane/release.pub \
  -state /data/fleet.json -listen-address 127.0.0.1 -port 8443 \
  -repositories repositories.json
```

Sync runs at startup and waits the configured interval after each pass.
Inspect server logs for rejected sources and bundles. Verified versions
remain available across restarts and source removal. Monitor disk space.
There is no eviction. Back up catalog.json and objects together. The catalog
holds local approval history, including UTC time and operator certificate
serial. Protect it like fleet state. Changing the release key requires a
separate catalog or migration because startup revalidates stored signatures.

## Review and deploy

Use the operator certificate and DEVICEPLANE_URL from the fleet guide.
Review the model, module or firmware target, versions, transitions, and
digests. The catalog key identifies the entire signed bundle.

```sh
dpctl catalog > catalog.json
jq 'to_entries[] | {id:.key, release:.value}' catalog.json
# Set ID to the reviewed release ID
dpctl approve "$ID"
jq -e --arg id "$ID" '.[$id].bundle | select(.module != null) |
  {bundle: ., targets: ["node1"]}' catalog.json > rollout.json
dpctl rollout rollout.json
```

The controller checks existing device and version constraints. Fleet drivers
automatically fetch by digest over mTLS. Only the current target may start
a download within five minutes of polling. Poll again to renew after expiry
or server restart. Each request checks approval and assignment. Agents
verify the original signed bundle and rehash cached payloads.

For local driver or firmware plans, extract the bundle with empty targets
and run dp-agent driver or firmware on a
trusted operator host with operator mTLS credentials. Keep operator keys
off fleet agents. Set DEVICEPLANE_URL, DP_CA, DP_CERT and DP_KEY. Commands
check online approval even on cache hits, activation and verification. They
fail if the manager is unreachable. For managed fleet flashing, see [Linux lifecycle](LIFECYCLE.md). Journal
inspection and emergency recovery remain available offline.

```sh
jq -e --arg id "$ID" '.[$id].bundle | select(. != null) |
  {bundle: ., targets: []}' catalog.json > local.json
dpctl revoke "$ID"
```

Revocation blocks new rollouts, jobs, claims, downloads and local updates. It
does not interrupt an active transfer or claimed execution, purge caches,
or interrupt emergency recovery. Reconcile affected hosts manually.
A revoked pending rollout can remain blocked until reapproval.
