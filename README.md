# DevicePlane

DevicePlane coordinates firmware and driver updates across physical and virtualised infrastructure. The [experimental Linux fleet workflow](LIFECYCLE.md) sequences firmware and driver updates across enrolled hosts. The [driver-only pilot](DRIVER_FLEET.md) supports idle Linux modules. Separate local Linux commands can replace an idle module or update device firmware.

Real firmware and driver operations require the [repository manager](REPOSITORIES.md), mTLS and an approved release. The development simulator uses a separate plaintext API. It cannot install hardware updates.

## Architecture

Only the repository manager contacts upstream repositories for hardware
updates. It keeps upstream credentials on the server and verifies each
bundle signature, payload size and SHA-256 digest before cataloging a release.

```mermaid
flowchart TB
    Source["HTTPS repositories"] -->|Signed bundles and binaries| Manager
    Operator["Operator · dpctl"] -->|Approve, revoke or submit a rollout| API

    subgraph Server["DevicePlane control plane"]
        Manager["Repository manager"] --> Catalog[("Release catalog and approval history")]
        Manager --> Mirror[("Verified artifact mirror")]
        API["mTLS API"] -->|Record decisions and check approval| Catalog
        API <-->|Assignments and results| Controller["Fleet controller"]
        Mirror -->|Approved files by digest| API
    end

    Fleet["Fleet agent"] -->|Poll, claim and report| API
    API -->|Assigned release and payload| Fleet
    Local["Local agent with operator credentials"] -->|Check release approval| API
    API -->|Approved payload on cache miss| Local
    Fleet -->|Drain and check health| Hooks["Local workload hooks"]
    Fleet -->|Apply and verify| Hardware["Firmware or idle driver module"]
    Hardware -->|Activation pending| Restart["Checkpoint and reboot"]
    Restart -->|Verify after boot| Fleet
    Local -->|Verify and apply| Device["Local driver or device firmware"]
```

**Fleet updates.** Only the current target can start a download within five
minutes of polling. The server checks approval again at claim time.
See [canary sequencing, reboot and quarantine](LIFECYCLE.md).

**Local updates.** Driver and firmware commands check approval online even
when the payload is cached. Emergency recovery
can run offline. See [repository setup and approval](REPOSITORIES.md).

The diagram covers hardware updates. The separate `-simulate` mode runs
without the repository manager and cannot install hardware updates.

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
bin/deviceplane -simulate -state deviceplane.json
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

In `-simulate` mode the API embeds the rollout controller. One process owns one JSON snapshot file. A mutex serialises mutations and the server replaces the snapshot before acknowledging writes. Restart with the same path to continue. Only one rollout runs at a time.

| HTTP request | Operation |
| --- | --- |
| GET /v1/state | Inventory, plans, status and per-device reports |
| POST /v1/devices | Register one device or refresh PCI metadata |
| POST /v1/rollouts | Validate the entire plan and start the canary |
| GET /v1/job?id=canary | Current assignment or JSON null |
| POST /v1/results | Report observed versions, health and steps |

Send JSON with Content-Type application/json. Clients default to http://127.0.0.1:8080 and accept DEVICEPLANE_URL. The server binds to loopback by default. Only override -listen-address on an isolated network. Use on a trusted development machine only. There is no authentication or TLS.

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

To add a provider, implement `sdk.Plugin.Name` and one or both of `sdk.Discoverer` and `sdk.Updater`. Register it in `agent.Builtins`. Registration alone cannot enable hardware writes. The simulator plugin API cannot trigger hardware writes.

Each call to `Updater.Open` validates the job without modifying the device and returns an isolated session. The agent quiesces the device, calls the two component methods in bundle order, activates, verifies both versions and resumes. On apply, activation or verification failure, the agent requests rollback and verifies the original versions before resuming. A failed rollback or recovery check leaves the simulated device paused for the remainder of that session. No session state survives process exit.

Run `go test -race ./...` for capability, isolation, failure and controller tests. See [the test plugin](internal/agent/plugin_test.go) for a fault-injection example.

## Signed artifacts (milestone 2.2)

See the [repository manager guide](REPOSITORIES.md) for private HTTPS sources, mirrored downloads and fleet approvals.

Run `sh scripts/signed-smoke.sh` with Go, OpenSSL and Python 3 to try a complete local release. The demo rejects an unsigned rollout, downloads two signed-manifest payloads over HTTPS, stops the file server and runs the second simulated device from the verified cache.

### Prepare a release

Copy [the example plan](examples/upgrade.json) to `release.json`. Add an `artifacts` object inside `bundle`. Each entry needs a direct HTTPS URL, exact byte count and lowercase SHA-256 digest of the intended payload. Both components are required for simulator bundles. Replace these illustrative values with your own.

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

## Local Linux driver engine (milestone 2.3)

The [driver engine](plugins/linuxdriver) supports a single idle, versioned, loadable module on a Linux maintenance host. Use a disposable test host with console access. The simulator rejects module releases. No remote API request can invoke this command.

Configure [operator mTLS](DRIVER_FLEET.md) and publish and approve the signed bundle through the [manager](REPOSITORIES.md) before running the agent.

1. Install the kmod tools and build the binaries as above. Use a trusted local workspace, cache, temporary directory and independently provisioned release public key.
2. Copy [examples/driver.json](examples/driver.json) to `driver.json`. Set the actual module name, model, versions, HTTPS URL, byte count and SHA-256 digest of the uncompressed candidate .ko file. Keep firmware unchanged and targets empty. The module name is canonical, with underscores. Model and firmware are operator assertions. The agent checks the model against the command line and does not probe hardware firmware.
3. Sign on the release machine and run preflight locally on the target.

```sh
bin/dpctl sign driver.json release-private.pem > signed-driver.json
bin/dp-agent driver -module demo_nic -model demo-nic \
  -trust-key release-public.pem -plan signed-driver.json
```

The default command stages files and reports readiness without changing any loaded module. Only an explicit `-apply` on the same command as root attempts replacement. Do not use this on a production system or a host that depends on this driver for access, storage or recovery.

### Execution and recovery

- Preflight checks the running module's version and live state, zero references, holders, visible driver bindings, module loading policy, installed rollback image, metadata and matching kernel vermagic. It checks the installed source version when sysfs exposes one. Both images must be uncompressed and report explicit versions.
- The dependency walk reports prerequisites in dependency-first order. Missing or inactive dependencies, cycles and soft dependencies block the operation. The agent does not automatically load prerequisites or unload other modules.
- Apply locks local DevicePlane driver operations, makes private copies, checks the candidate digest again and repeats the idle checks before removal. It invokes rmmod and insmod without force flags. The kernel still enforces its own ABI and module signature requirements. Bundle signing is a separate release check.
- The agent verifies the live state and version. On load or verification failure, it attempts to restore the previous image. A failed transition exits nonzero even after successful recovery. Inspect the JSON status for `blocked`, `ready`, `updated`, `rolled-back` or `recovery-required`. The last status requires manual intervention. The agent refuses to remove a newly busy module during recovery.
- This changes running state only. It does not install packages, preserve module arguments, rebuild initramfs, perform device health probes, unbind devices or persist an update across reboot. Use modules that work with default parameters. Local writes use the recovery journal described below. Other host tools can race the checks. Keep the host under exclusive maintenance.

Run `go test -race ./plugins/linuxdriver ./internal/artifact` for isolated tests. They emulate sysfs and kmod and never modify the running kernel.

## Local firmware engine (milestone 2.4)

The [Linux firmware engine](plugins/firmware) operates on one explicitly selected device. For fleet execution, use [lifecycle enrollment](LIFECYCLE.md). These adapters have been tested with command fixtures only. Firmware changes can interrupt service and may be irreversible. Use a dedicated lab host with exclusive device ownership, drained workloads, console access and a vendor recovery procedure. The agent does not establish those conditions for you.

### Prepare a signed release

Configure operator mTLS and publish and approve the signed bundle through the [manager](REPOSITORIES.md) before running any firmware command.

Copy [examples/firmware.json](examples/firmware.json) to `firmware.json`. Set the exact device identity, model, versions, URL, byte count and SHA-256 digest. Keep the driver version unchanged and targets empty. The unchanged driver is an operator assertion. Use the key setup from milestone 2.2. Keep the private signing key off the device host.

| Backend | Signed firmware_target fields | Supported model and operations |
| --- | --- | --- |
| devlink | backend, device (pci/0000:01:00.0), serial, version_key | Requires fixed board.id as model, serial_number (or board.serial_number), and the selected running version field. Stage uses a temporary file in /lib/firmware. Activation uses fw_activate and requires the target stored version. |
| nvme | backend, device (/dev/nvme0), serial, slot (1–7) | Use controller model and serial. A dword-aligned payload goes to an empty, writable, inactive slot. Stage commits action 0. Activate selects the staged revision for the next reset with action 2. No controller reset is issued. |
| fwupd | backend, device (full lowercase 40-character device ID) | Use the exact device Name as model. Requires an updatable device, a CAB archive and fwupdmgr with device-specific local-install support. Install combines device operations. |

Use the backend name from the first column as the value of backend. The signature includes the target and release metadata. Provision trusted tools and storage locally. Preflight downloads and verifies the payload, checks device identity and inspects the running version without requesting a write.

```sh
# Release machine
bin/dpctl sign firmware.json release-private.pem > signed-firmware.json

# Target host
bin/dp-agent firmware -plan signed-firmware.json -trust-key release-public.pem \
  -device pci/0000:01:00.0
```

The default operation is `preflight`. After maintenance preparation, root can explicitly select one write operation with `-operation stage -apply`, `-operation activate -apply` or `-operation install -apply`, according to the backend. Even staging may change persistent hardware state. The agent never requests a host reboot. For a fresh read after the device returns, use `-operation verify` without `-apply`.

Activation and verification authenticate the signed plan without downloading the payload again. Activation checks identity and the reported staged revision. Version strings cannot prove the contents of a device slot. Maintain exclusive control between operations. Local writes use the recovery journal below. Automatic firmware rollback is unavailable.

| JSON status | Meaning |
| --- | --- |
| ready | Preflight checks passed. Vendor acceptance and activation support remain untested. |
| staged | Device reports the target stored version. |
| reset-required | NVMe reports the selected slot pending reset. Arrange maintenance separately and verify again. |
| verification-pending | Check the fwupd device instructions and verify again after completing any required steps. |
| verified | The device reports the target running version. Workload health needs separate checks. |
| blocked | A prerequisite failed or the requested version could not be verified. |
| recovery-required | Write failed or its outcome is uncertain. Inspect the device before attempting another operation. |

Only `verified` confirms a running version. A zero exit status can also mean an intermediate operation completed. Run `go test -race ./plugins/firmware ./cmd/dp-agent ./internal/artifact` to exercise command fixtures, explicit write authorization and signature binding.

## Compatibility-aware host planning (milestone 2.5)

Preview a maintenance window without contacting the host or changing controller state.

```sh
go run ./cmd/dpctl plan examples/host-plan.json
```

The same JSON request works with the running controller.

```sh
curl -fsS -H 'Content-Type: application/json' \
  --data-binary @examples/host-plan.json http://127.0.0.1:8080/v1/plan
```

The [example](examples/host-plan.json) updates the NIC driver first. It then groups the NIC and storage firmware changes into one host reboot. The DPU depends on the NIC, so its device reset comes after the reboot and verification.

### Inputs and ordering

Provide one host and a list of devices. Each device has a unique ID, model, current and desired version pairs, approved directed transitions and optional prerequisite device IDs in `after`. Each prerequisite must reach its target and pass verification before the dependent starts. Independent devices are assumed to tolerate a shared reboot. Declare dependencies explicitly when they cannot.

Use exact versions from a validated compatibility matrix. The planner treats versions as opaque strings. A transition permits only its stated direction. Include intermediate releases as additional edges when needed. The planner does not infer vendor support, probe hardware or check artifact availability.

| Activation | Meaning |
| --- | --- |
| live | One component changes without a reset. |
| device-reset | One component changes with a device reset. |
| host-reboot | One component becomes active at the next host boot. |
| joint-reboot | Both components change together at boot. Only declare this when the platform guarantees atomic activation. |

The [planner](planner) searches each device's graph for the fewest host reboots, then device resets, then update steps. Equal-cost routes use discovery order. A device already at its target needs no update. Missing prerequisites, dependency cycles, malformed transitions and unreachable targets fail the whole request. HTTP previews return 422 for invalid plans and 400 for malformed input.

### Reading a plan

Process rounds in order. Within each round, complete and verify each sequential change before the next. Stage all changes in the reboot group, reboot once if the group is nonempty, then verify every expected version pair before moving on. Stop on drift or failure. These are instructions for a future executor. A preview cannot execute hardware operations, issue reboots or create a rollout.

### Enforcing a simulator rollout order

[The simulator example](examples/compatible-rollout.json) uses the same transition format inside a rollout bundle. Both controller and agent check every intermediate pair in the supplied order. Only direct live changes are accepted. Bridge releases, resets and reboots remain preview-only. The transition list is covered by the release signature when signed. Legacy simulator bundles without a policy retain their original behavior. Host previews are separate from signed release manifests.

## Host transaction journal and recovery (milestone 2.6)

Linux driver and firmware writes share one root-owned journal at `/var/lib/deviceplane/transaction.json`. Put this directory on persistent local storage that supports atomic rename and file and directory sync. Its mode must be 0700. Keep the original release public key available across reboots.

The agent records the signed release, operation, boot IDs, timestamps and progress before issuing each modifying command. It syncs a temporary file, replaces the record and syncs the directory. A checksum detects accidental changes. Driver replacement saves a separate hashed copy of the original module before removal. A host lock is inherited by hardware commands. The latest transaction stays available until the next one starts.

Only one unresolved hardware operation is allowed per host. A staged firmware release permits activation of that same signed release. Other writes remain blocked until reconciliation. Read-only preflight and firmware verification do not update the journal. Planner reboot groups remain previews. The lifecycle agent also persists reboot checkpoints and undelivered reports separately.

### After an interruption or planned reset

Keep workloads drained. As root, inspect the journal and reconcile it against the running device using the trusted release key.

```sh
bin/dp-agent journal
bin/dp-agent recover -trust-key release-public.pem
```

An empty journal prints `null`. For an open transaction, recovery authenticates the saved bundle without downloading artifacts and probes hardware. Inspect the final event. A pending status may return exit code zero. Repeating recovery on a completed transaction prints the saved outcome without probing again.

| Last event | Next action |
| --- | --- |
| updated, verified | Check service and hardware health before resuming workloads. |
| source-confirmed, rolled-back | Original version observed. Diagnose the failed update before trying again. |
| staged | Inspect the staged revision. Activation requires the matching signed plan and an explicit local apply. |
| reset-required, verification-pending | Follow the device maintenance procedure, then run recovery again. |
| intent or before event | A command may have run. Reconcile before requesting another write. |
| recovery-required | Inspect device identity, kernel logs and vendor status. Do not replay an uncertain flash. |

If the driver is missing on the **same boot**, an operator can request `bin/dp-agent recover -trust-key release-public.pem -restore-driver`. The agent checks the saved digest, module name and original version before loading the backup. It never unloads an unexpected module during recovery. A changed boot ID blocks backup loading. Use the host's normal recovery procedure if a reboot left the module absent.

Firmware recovery never issues a flash, activation, reset or reboot. If a vendor inspection independently confirms an interrupted operation has ended with no pending change, use `bin/dp-agent recover -trust-key release-public.pem -confirm-source`. This requires the original running version and no conflicting staged or pending state. If the device identity differs or the journal is damaged, retain the files and investigate manually.

Run `go test -race ./internal/journal ./plugins/linuxdriver ./plugins/firmware` for subprocess exit, lock inheritance, disk errors, backup and journal corruption, simulated boot changes, and device reconciliation tests. These fixtures do not reproduce a physical power failure or guarantee that a particular device can recover from an interrupted flash.

## Lima integration on Apple Silicon

Run `python3 tests/lima/run.py` from the repository root with Go 1.22+, Python 3.9+,
Rancher Desktop's Docker engine (context `rancher-desktop`) and a running ARM64
Linux Lima VM named `dp-guest`. The VM needs readable PCI sysfs, executable
`/tmp` and access to host loopback through Lima's default gateway `192.168.5.2`.
Set `LIMA_VM` to select another guest or `LIMACTL` to specify the executable path.
The script checks PATH and Rancher Desktop's bundled Lima automatically.

Each run builds the current checkout and publishes the guest's PCI inventory
to a temporary container on a dynamic loopback port. Two simulated devices
exercise canary rollback, a control plane outage during retry, and rollout
completion after restart. The script removes its container and temporary files
on success or failure. Docker may retain build cache and images.
It leaves the installed agent, live control plane and guest drivers untouched.

### Real kernel module upgrade and recovery on Apple Silicon

Run `python3 tests/lima/driver_recovery.py` from the repository root. Use Go
1.22+, Python 3.9+ and Lima with Apple's `vz` driver. Allow network access for
the Ubuntu 24.04 ARM64 image and build packages. The guest needs matching
kernel headers and a kernel that accepts locally built modules.

The runner creates a unique `dp-driver-test-*` VM with two CPUs, 2 GiB RAM,
a 12 GiB sparse disk and no shared host directories. It runs the local
`dp-agent driver` and `recover` commands independently of Docker and
`dp-guest`. Only run the Python entry point. The shell scripts are guest-only.

The test builds three versions of the hardware-independent QEMU fixture and
signs the upgrade plans with a temporary key. It checks the live module version
and journal after a rejected v3 insertion, crashes after removal and insertion,
and a successful v1 to v2 upgrade. A private mount namespace confines the
kmod wrappers to the test. The runner then force-stops the VM during removal
and boots the same disk. Recovery must reject the previous boot's backup.
The harness reloads installed v1 and checks that the agent confirms it.

The runner deletes its VM on exit, including on test failure. If the runner
itself is killed, use `limactl list` to identify the leftover test VM and
`limactl delete --force <test-vm-name>` to remove it.

## QEMU integration and fault injection (milestone 2.7)

Run the [two-boot integration test](tests/qemu/run.sh) as an unprivileged user on x86-64 Linux. It uses QEMU software emulation, no guest network, a temporary ext4 image and a custom module with no hardware bindings. The host never loads the module. The guest runs the production agent binary with real kmod commands. Fault injection is confined to [guest wrappers](tests/qemu/inject.sh).

### Requirements

- Go 1.22+, Python 3, Bash, OpenSSL with Ed25519, GNU make, matching GCC, binutils, kmod, cpio, busybox-static, e2fsprogs and qemu-system-x86 with SeaBIOS. Include the administrative tool directories in PATH.
- A matching readable Linux image, headers and module tree. Tested with Debian 13 cloud-amd64 kernel 6.12.117+deb13-cloud-amd64 and QEMU 10.0.13. The guest needs built-in ext4, virtio-pci, serial console, devtmpfs, initramfs support and loadable, unloadable test modules. Virtio block can be built in or a standalone module. Use an isolated test kernel that accepts the locally built fixture.
- The script uses the running kernel release by default. Select an installed Debian cloud kernel explicitly when the host kernel is unsuitable.

```sh
KREL=6.12.117+deb13-cloud-amd64 bash tests/qemu/run.sh
```

Override KERNEL, MODDIR and KDIR for nonstandard kernel image, module tree and header build locations. BIOS and QEMU_DATA can override QEMU's firmware locations. No KVM access is required. Run only the host script. The init and injection scripts are guest-only.

### What the guest checks

The harness signs release plans with a temporary key. Only the public key, signed plans and cached payloads enter the initramfs. The first boot checks preflight and the following outcomes.

| Serial marker | Assertion |
| --- | --- |
| DP_ROLLBACK_PASS | Version 3 rejects insertion and the agent reloads version 1. |
| DP_RESTORE_PASS | Killing the agent after removal blocks another update. Explicit same-boot restoration recovers version 1. |
| DP_RECONCILE_PASS | Killing the agent after successful insertion leaves version 2 running. Recovery recognizes the update. |
| DP_UPDATE_PASS | The normal signed update reaches version 2 and records completion. |
| DP_POWER_CUT | The host kills QEMU immediately after removal, before the wrapper returns. |
| DP_REBOOT_PASS | The second guest reads the existing journal, rejects the previous boot's backup, then confirms the original module after the guest reloads it from the installation tree. |

The script exits nonzero on a missing checkpoint or a 120-second per-boot timeout. It deletes temporary images and keys on exit. A forced VM stop tests guest crash recovery with a surviving virtual disk. Physical power loss, real device bindings and firmware flashing remain separate lab tests.

## Experimental Linux releases

[GitHub Releases](https://github.com/workflow-estate/DevicePlane/releases) distributes deviceplane, dp-agent and dpctl separately for amd64 and arm64. Choose a tar archive, Debian package or RPM. The agent package includes a disabled one-shot systemd service that logs local PCI inventory. Set the ownership label in /etc/deviceplane/agent.env. No service runs hardware writes.

The control plane image is published at ghcr.io/workflow-estate/deviceplane with a version tag. It runs as UID 65532 and stores snapshots in /data. For builds from this tree, supply the [managed server arguments](REPOSITORIES.md), mounted credentials and CA roots. Use `-simulate -listen-address 0.0.0.0` only for the isolated demo. The following legacy image predates the manager. Keep its unauthenticated API on a trusted network. The image listens on all interfaces inside the container. Publish to loopback only and isolate it from untrusted containers.

```sh
docker run --rm -p 127.0.0.1:8080:8080 -v deviceplane-state:/data ghcr.io/workflow-estate/deviceplane:v0.1.0
```

### Check release downloads

Download the checksum list and its Sigstore bundle alongside the desired packages. For a release built from main, first authenticate the list and then verify the files. For tag-triggered releases, use the exact tag ref in the workflow identity.

```sh
cosign verify-blob --bundle checksums.sigstore.json \
  --certificate-identity https://github.com/workflow-estate/DevicePlane/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
sha256sum --check --ignore-missing checksums.txt
gh attestation verify dpctl_0.1.0_linux_amd64.deb --repo workflow-estate/DevicePlane
```

### Release process

Pull requests and main run Go tests, cross-compilation, vulnerability scans, signed smoke tests and two-boot QEMU recovery. The security scan also runs weekly. To request a new experimental release, change packaging/version to a new vMAJOR.MINOR.PATCH on main or push a matching new version tag on a commit reachable from main. The release workflow reruns all three checks on the release commit. Only its publication job has write permissions. It validates GoReleaser output, generates a binary SPDX SBOM, signs checksums and the image with keyless Cosign, creates GitHub provenance attestations and uploads release assets. Existing releases are not overwritten.

### Agent container

The [dp-agent package](https://github.com/workflow-estate/DevicePlane/pkgs/container/dp-agent) supports Linux amd64 and arm64. It runs as UID 65532 and defaults to a single read-only PCI scan with the node label local. To identify a host explicitly, run the following on Linux.

```sh
docker run --rm --read-only --cap-drop ALL --network none \
  ghcr.io/workflow-estate/dp-agent:v0.1.0 -scan -node "$(hostname)"
```

Inventory reflects the sysfs devices visible inside the container. The image exits after printing JSON. It includes the agent binary only. Use the native agent for privileged driver and firmware operations. The initial v0.1.0 image uses the existing signed release archives. Future releases publish and sign both images.
