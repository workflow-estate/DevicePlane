# DevicePlane

DevicePlane coordinates firmware and driver updates across physical and virtualised infrastructure. This first Go prototype runs locally. Real Linux PCI inventory is read-only. All update, drain, health check and recovery operations run in a simulator.

## Run the demo

Use Go 1.22 or newer. There are no external Go dependencies.

```sh
go test ./...
go vet ./...
sh scripts/smoke.sh
```

The smoke test starts a temporary control plane on loopback port 18091 (override with PORT), registers two simulated hypervisor devices and injects a canary failure. It checks that the second target stays blocked, then launches a successful rollout. Temporary state is deleted on exit.

## Explore manually

From the repository root, build the three binaries and start the server.

```sh
go build -o bin/ ./cmd/...
bin/deviceplane -state deviceplane.json
```

In another terminal, register two simulated NICs and submit the example plan.

```sh
bin/dp-agent -sim canary -owner hypervisor -once
bin/dp-agent -sim second -owner host -once
bin/dpctl rollout examples/upgrade.json
bin/dp-agent -sim canary -owner hypervisor -once
bin/dp-agent -sim second -owner host -once
bin/dpctl status
```

Omit `-once` to poll every second. Add `-fail-health` to the canary execution to exercise rollback. A failed rollout stops and retains its history. Earlier successful targets stay updated. A new plan must match the current version pair on every target. Use a fresh state path for another clean demo.

## Linux inventory

```sh
bin/dp-agent -scan -node hv01 -owner hypervisor
```

Add `-publish` to register the scan. IDs combine node name and PCI address. The agent reads vendor and device IDs, bound driver name and optional module version from sysfs. Unknown versions remain empty. Firmware discovery needs vendor adapters. Ownership is operator-supplied metadata. Guest and real PCI records are excluded from simulated updates.

## Control plane

The API embeds the rollout controller. One process owns one JSON snapshot file. A mutex serialises mutations and the server replaces the snapshot before acknowledging writes. Restart with the same path to continue. Only one rollout runs at a time.

| HTTP request | Operation |
| --- | --- |
| GET /v1/state | Inventory, plans, status and per-device reports |
| POST /v1/devices | Register one device or refresh PCI metadata |
| POST /v1/rollouts | Validate the entire plan and start the canary |
| GET /v1/job?id=canary | Current assignment or JSON null |
| POST /v1/results | Report observed versions, health and steps |

Send JSON with Content-Type application/json. Clients default to http://127.0.0.1:8080 and accept DEVICEPLANE_URL. The server binds to loopback. Use on a trusted development machine only. There is no authentication or TLS.

A bundle declares the exact model, source pair, target pair and component order. Operators supply compatibility information. DevicePlane checks these constraints but does not certify vendor compatibility. The next target becomes eligible only after a healthy report matching both target versions. Identical reports can be retried. Polling can redeliver a job, so run one simulator per ID. Offline agents leave the rollout waiting.

## Before real updates

Real adapters need verified ownership across guests and hosts, signed artifacts, vendor-specific activation and recovery policies, workload coordination, exclusive execution leases and a durable agent journal. Some hardware cannot roll back firmware. Such devices need an explicit recovery or quarantine path.

## License

MIT. See [LICENSE](LICENSE).

## Device plugin SDK (milestone 2.1)

The public [Go SDK](sdk/plugin.go) defines in-process plugins. Plugins are compiled into the agent and registered at startup. No shared objects or external plugin processes are loaded.

| Provider | Discovery | Update session |
| --- | --- | --- |
| [pci](plugins/pci/pci.go) | Linux sysfs | Unavailable |
| [sim](plugins/sim/sim.go) | CLI registration | In-memory simulation |

To add a provider, implement `sdk.Plugin.Name` and one or both of `sdk.Discoverer` and `sdk.Updater`. Register it in `agent.Builtins`. Registration alone cannot enable hardware writes. The controller and agent both restrict updates to the simulator.

Each call to `Updater.Open` validates the job without modifying the device and returns an isolated session. The agent quiesces the device, calls the two component methods in bundle order, activates, verifies both versions and resumes. On apply, activation or verification failure, the agent requests rollback and verifies the original versions before resuming. A failed rollback or recovery check leaves the simulated device paused for the remainder of that session. No session state survives process exit.

Run `go test -race ./...` for capability, isolation, failure and controller tests. See [the test plugin](internal/agent/plugin_test.go) for a fault-injection example.

## Signed artifacts (milestone 2.2)

Run `sh scripts/signed-smoke.sh` with Go, OpenSSL and Python 3 to try a complete local release. The demo rejects an unsigned rollout, downloads two signed-manifest payloads over HTTPS, stops the file server and runs the second simulated device from the verified cache.

### Prepare a release

Copy [the example plan](examples/upgrade.json) to `release.json`. Add an `artifacts` object inside `bundle`. Each entry needs a direct HTTPS URL, exact byte count and lowercase SHA-256 digest of the intended payload. Both components are required. Replace these illustrative values with your own.

```json
{
  "artifacts": {
    "firmware": {
      "url": "https://releases.example.org/nic/fw.bin",
      "size": 1048576,
      "sha256": "<64 lowercase hex digits>"
    },
    "driver": {
      "url": "https://releases.example.org/nic/driver.pkg",
      "size": 2097152,
      "sha256": "<64 lowercase hex digits>"
    }
  }
}
```

Generate an Ed25519 key pair once on the signing machine. Keep the private key there and distribute the public key to agents through a trusted channel.

```sh
umask 077
openssl genpkey -algorithm ED25519 -out release-private.pem
openssl pkey -in release-private.pem -pubout -out release-public.pem
bin/dpctl sign release.json release-private.pem > signed.json
```

Start the control plane and register the two example agents as in the manual demo. For signed rollouts, supply the public key on every agent invocation. With the two devices at the example source versions, run the following.

```sh
bin/dpctl rollout signed.json
bin/dp-agent -sim canary -owner hypervisor -once -trust-key release-public.pem
bin/dp-agent -sim second -owner host -once -trust-key release-public.pem
bin/dpctl status
```

### Verification and storage

- The Ed25519 signature covers the bundle model, source and target versions, order and both artifact descriptors. Targets remain an operator choice. The signed bytes are the prefix `DevicePlane/bundle/v1` followed by a newline and Go JSON encoding of the SDK bundle with its signature omitted. Use `dpctl sign` for consistent encoding.
- With `-trust-key`, missing or invalid signatures fail preflight before download. Without a key, only the original artifact-free simulator workflow is allowed. URLs appear in API state and snapshots, so keep credentials out of them.
- Each HTTPS request has a 15-minute timeout, rejects redirects and enforces the declared size up to 8 GiB per file. The agent hashes downloads while streaming to private temporary files. It syncs and renames each verified file within the cache directory. A verified first file can remain cached if the second fails.
- The default cache is `.deviceplane-cache`. Use `-cache DIR` for a private directory under a trusted parent. Hits are rehashed. Corrupt entries trigger a new download. There is no automatic eviction.
- Plugins receive both local paths through `Bundle.Artifacts` only after verification. Paths are excluded from JSON. The simulator exercises the workflow without installing either file. Release verification does not provide control-plane authentication, rollback protection against older signed releases or hardware compatibility certification.
