# Coordinated Linux fleet updates

This experimental workflow can flash real hardware. Test on disposable hosts
with independent console access, exclusive device ownership and a vendor recovery
plan. Start with one canary. The controller runs one step on one host at a time.
Each host enrolls one firmware device and one versioned Linux module. Operators
must validate their relationship and vendor compatibility. The agent cannot
infer either from a PCI scan.

## Enroll a host

1. Configure [fleet mTLS](DRIVER_FLEET.md#enrollment) and the
   [repository manager](REPOSITORIES.md). Use an agent certificate on each
   host and a separate operator certificate for dpctl. Set DEVICEPLANE_URL,
   DP_CA, DP_CERT and DP_KEY. Upgrade the server and clients together.
2. Adapt [the host file](examples/lifecycle-host.json) on each host. Set the
   certificate's agent ID, installed module, exact firmware target and an
   absolute executable path. Use the target fields from the approved release.
   Supported probes are devlink, fwupd and NVMe. Protect the configuration,
   hooks and public key against modification. Keep /var/lib/deviceplane and
   /var/lib/deviceplane-lifecycle on persistent storage.
3. Install a site-specific hook. The agent executes it directly as root with
   the action and enrolled ID as two arguments, a fixed PATH and LC_ALL=C.
   Exit zero only after the requested condition holds. Each action has a
   ten-minute timeout. Make all actions idempotent and reject unknown actions.

| Action | Hook responsibility |
| --- | --- |
| drain | Stop scheduling work, move workloads and verify the device is idle. Maintain that state across reboots and repeated calls. |
| health | Test device and service readiness while the host is drained. Return failure for any unsafe condition. |
| resume | Restore service only after the last step. Leave the host isolated on failure. |
| reboot | Request a controlled host reboot when explicitly enabled and appropriate for this hardware. |

Run as root on each host before submitting a plan.

```sh
dp-agent lifecycle -config /etc/deviceplane/host.json -trust-key /etc/deviceplane/release.pub
```

With no assignment this reads the device model and running firmware, checks
the configured identity, reads the loaded module version from sysfs and
registers the pair. The server stores a digest of the target settings.
A matching driver-only enrollment can migrate while idle. Stop the old
fleet-driver poller first. Changing a lifecycle target requires a new identity.

## Prepare and review

Sign and publish separate bundles for each transition. For example, to move
from firmware 1 and driver 1 to firmware 2 and driver 2, publish firmware
1 → 2 with driver 1 unchanged, then driver 1 → 2 with firmware 2 unchanged.
Each firmware bundle must match the enrolled target, including any serial
number and slot. Review and approve each exact release with dpctl.

```sh
dpctl status
dpctl catalog
dpctl prepare examples/lifecycle-goal.json > rollout.json
```

Edit [the goal](examples/lifecycle-goal.json) for your environment first.
The first ID is the canary. Prepare uses approved model, target, module and
version matches. It estimates devlink changes as device resets and other
firmware changes as host reboots. Actual activation depends on device
responses. An ambiguous transition or missing path blocks preparation.
A runtime module replacement must come last. It requires an idle unbound
module and an installed uncompressed rollback image. A subsequent reboot
can restore the installed driver. DevicePlane does not change the boot image.

Inspect the sequences in rollout.json. The legacy top-level bundle is empty.
After review, submit with `dpctl rollout rollout.json`. The server checks all
signatures, approvals and version chains before scheduling any step. Plans
share the fleet API's 1 MiB request limit. Multi-device reboot groups remain
a planning feature.

## Execute one step

Run the enrollment command again to stage and preflight the current job.
Preflight can require a manually drained host. To authorize a step during
maintenance, run the following on the eligible agent.

```sh
dp-agent lifecycle -config /etc/deviceplane/host.json -trust-key /etc/deviceplane/release.pub -apply
```

Each invocation handles at most one step. Repeat under a local maintenance
schedule and monitor `dpctl status`. The agent claims the job, drains the
host, checks inventory and approval, runs hardware preflight and performs
the signed operation. Firmware may require staging and activation or a
single fwupd install. No operator credentials are needed on the host.

If a reset is pending, the agent saves the release, claim and boot ID in
/var/lib/deviceplane-lifecycle/progress.json. Arrange the vendor-required
restart and run the same command after boot. Adding `-reboot` to the original
apply command authorizes the reboot hook. It does not install a startup
service. A new boot must verify the matching journal and firmware before
completion. An unchanged boot ID blocks retry. Some hardware needs an
operator-controlled power cycle.

The agent verifies both running versions and calls health at every step.
It calls resume only after the final step on that host. The next host waits
for the complete sequence. A pending report is retried before any new job
on the next invocation. Claims never expire automatically.

## Failure and recovery

- A failed step stops the rollout and quarantines the target in the controller.
  Verify workload isolation separately. Driver replacement can roll back
  through the driver engine. There is no automatic firmware rollback or
  reversal of earlier successful steps.
- For an unclaimed step blocked by a missing payload or revoked release,
  submit an operator action with `dpctl maintenance action.json`, for example
  `{"action":"stop","id":"node1","rollout":1,"step":1}`. Steps start at one.
- If execution was interrupted after claim without a checkpoint, halt the
  poller and inspect the device and [host journal](README.md#host-transaction-journal-and-recovery-milestone-26).
  Never repeat an uncertain write. After manual reconciliation, use the
  agent certificate to POST a failed result to /v1/results. Include the
  actual rollout, step, ID and observations, for example
  `{"rollout":1,"step":1,"id":"node1","observed":{"driver":"1","firmware":"1"},"healthy":false,"steps":["reconciled"]}`.
  Preserve any obsolete checkpoint for review and move it aside only after
  confirming the controller recorded the failure and the host is safe.
- After repair, refresh inventory, verify health and restore workloads under
  local policy. While the fleet is idle, an operator can clear the matching
  quarantine using `dpctl maintenance action.json` with
  `{"action":"clear-quarantine","id":"node1","rollout":1}`.
  This permits a new plan. It cannot resume a failed rollout.
