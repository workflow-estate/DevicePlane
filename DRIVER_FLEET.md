# Linux driver fleet pilot

Use only disposable Linux hosts with an idle, unbound test module and an
independent console. The agent performs real kernel changes. This mode covers
runtime replacement only. It does not update the installed boot image, flash
firmware, drain workloads or check application health. A reboot can revert the
module. Existing PCI inventory, simulator agents and the plaintext API cannot
participate.

For coordinated firmware and driver changes use the [lifecycle agent](LIFECYCLE.md).

## Enrollment

Use a dedicated CA with controlled issuance. Supply DP_CA (CA PEM), DP_CERT
(certificate chain PEM) and DP_KEY (private key PEM) separately to each process.
Use a server certificate valid for the API hostname, and distinct client
certificates with client authentication usage and exactly one URI SAN.

- The operator uses `spiffe://deviceplane/operator`.
- Each host uses `spiffe://deviceplane/agent/node1`, replacing node1 with its
  unique ID (1–80 ASCII letters, digits, hyphens or underscores).

Protect private keys and release trust files from modification. Use a separate
Ed25519 signing key offline. Neither server nor agents need its private key.
Give the server a new persistent state path owned by one process. Do not share
or restore an older snapshot while agents are operating.

```sh
deviceplane -repositories /etc/deviceplane/repositories.json -fleet-trust-key /etc/deviceplane/release.pub -state /data/fleet.json \
  -listen-address 127.0.0.1 -port 8443
```

Use a reachable private interface for remote hosts. Set DEVICEPLANE_URL to the
matching HTTPS origin without a trailing slash on all clients. The [repository manager](REPOSITORIES.md) uses system HTTPS roots for upstream requests. Agents fetch from the control plane over mTLS.

## Maintenance procedure

1. On each test host, load the original fixture from the installed module tree.
   Run the following as root with its own TLS credentials. Use the same local
   enrollment values throughout. Firmware is a local assertion and must remain
   unchanged. The running driver version comes from sysfs.

   ```sh
   dp-agent fleet-driver -id node1 -module dp_fixture -model fixture \
     -firmware 1 -trust-key /etc/deviceplane/release.pub
   ```

2. Check registration with `dpctl status` using operator credentials. Prepare
   a signed driver-only bundle as for the local driver command. Set plan
   targets to the enrolled IDs in canary-first order. The release signature
   covers the bundle. The authenticated operator controls target selection.
   Publish the signed bundle, review it with `dpctl catalog`, and run `dpctl approve ID`. Submit with `dpctl rollout signed-plan.json`.
3. Repeat the host command for the eligible target to stage and preflight.
   Confirm it prints `ready`. During the approved maintenance window repeat
   with `-apply` to claim and execute one assignment. A host with no job only
   refreshes inventory. Run once per target in order or schedule these one-shot
   invocations under local maintenance policy. Check `dpctl status` after each.
4. A failed verification stops the rollout. A claim persists across restarts
   and never expires automatically. If a process or connection fails, stop
   further invocations and inspect the agent journal and actual running module.
   Follow the local recovery instructions in README.md. Never clear a claim by
   replacing the state file. If only delivery failed, verify the observed state
   and replay the exact printed result JSON to POST /v1/results with that
   agent's credentials. An interrupted claim without a trustworthy result
   requires manual reconciliation and a failed report for that ID and rollout
   with healthy=false and the actual observed versions. Do not report success
   from a version string alone.

## Validation limits

`go test -race ./internal/plane -run TestFleetTLS` uses real loopback TLS and
test clients. It exercises the controller with constructed reports. Before
production use, validate end-to-end execution and interruption on each supported
kernel, add workload-specific health gates and durable report delivery, and
review enrollment, certificate rotation, audit retention and recovery procedures.
