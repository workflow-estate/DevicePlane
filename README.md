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
