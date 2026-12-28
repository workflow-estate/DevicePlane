"""Exercise a disposable DevicePlane container from an existing ARM64 Lima VM."""
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time
from contextlib import ExitStack

ROOT = Path(__file__).resolve().parents[2]
LIMA = os.getenv("LIMACTL") or shutil.which("limactl") or (
    "/Applications/Rancher Desktop.app/Contents/Resources/resources/darwin/lima/bin/limactl"
)
VM = os.getenv("LIMA_VM", "dp-guest")
SHELL = [LIMA, "shell", "--workdir=/tmp", VM]
DOCKER = ["docker", "--context", "rancher-desktop"]


def run(*args, **kwargs):
    return subprocess.check_output(args, cwd=ROOT, timeout=120, **kwargs).decode().strip()


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def exercise(container, binary, ctl):
    def endpoint():
        port = run(*DOCKER, "port", container, "8080/tcp")
        check(re.fullmatch(r"127\.0\.0\.1:\d+", port), f"Unexpected binding: {port}")
        return "http://" + port

    url = endpoint()

    def control(*args, **kwargs):
        return json.loads(run(ctl, *args, **kwargs, env=dict(os.environ, DEVICEPLANE_URL=url)))

    def ready():
        for _ in range(30):
            try:
                return control("status", stderr=subprocess.DEVNULL)
            except subprocess.CalledProcessError:
                time.sleep(0.5)
        return control("status")

    def agent(*args):
        return [*SHELL, "env", "DEVICEPLANE_URL=" + url.replace("127.0.0.1", "192.168.5.2"),
                binary, *args]

    def simulate(name, *flags):
        return run(*agent("-sim", name, "-once", "-owner", "hypervisor", *flags))

    check(not ready()["devices"], "Expected empty test inventory")
    scan = ("-scan", "-owner", "guest", "-node", "lima-test", "-publish")
    records = json.loads(run(*agent(*scan)))
    inventory = {d["id"]: d for d in records}
    check(records and all(d["provider"] == "pci" and d["owner"] == "guest"
                          for d in records), "Expected guest PCI devices")
    check(control("status")["devices"] == inventory, "Published inventory differs")
    print(f"PASS: registered {len(records)} guest PCI devices", flush=True)

    plan = "examples/upgrade.json"
    bundle = json.loads((ROOT / plan).read_text())["bundle"]
    simulate("canary")
    simulate("second")
    control("rollout", plan)
    check(not simulate("second"), "Second target ran before canary")
    failure = json.loads(simulate("canary", "-fail-health"))
    check(not simulate("second"), "Second target ran after failure")
    state = control("status")
    failed = state["rollouts"][0]
    check(failed["status"] == "failed" and failed["results"] == [failure]
          and not failure["healthy"] and "rollback" in failure["steps"]
          and all(state["devices"][name]["current"] == bundle["from"]
                  for name in ("canary", "second")), "Canary rollback failed")
    print("PASS: failed canary rolled back and blocked second target", flush=True)

    control("rollout", plan)
    simulate("canary")
    before = control("status")
    check(before["rollouts"][-1]["status"] == "running", "Expected pending rollout")
    run(*DOCKER, "stop", "-t", "2", container)
    offline = subprocess.run(agent(*scan), capture_output=True, timeout=30)
    check(offline.returncode and b"/v1/devices" in offline.stderr,
          f"Expected publish failure during outage: {offline.stderr!r}")
    run(*DOCKER, "start", container)
    url = endpoint()  # Docker may reassign an ephemeral port on restart.
    check(ready() == before, "State changed across restart")
    run(*agent(*scan))
    check(control("status") == before, "Inventory refresh changed state")
    print("PASS: outage, persisted state and agent reconnection", flush=True)

    simulate("second")
    final = control("status")
    first, last = final["rollouts"]
    check(first == failed and last["status"] == "succeeded"
          and [r["id"] for r in last["results"]] == ["canary", "second"]
          and all(r["healthy"] and final["devices"][r["id"]]["current"] == bundle["to"]
                  for r in last["results"]), "Rollout did not finish correctly")
    print("PASS: resumed rollout and verified target versions")


def main():
    check(run(*SHELL, "uname", "-m") == "aarch64", "Expected an ARM64 Linux guest")
    with ExitStack() as cleanup:
        tmp = Path(cleanup.enter_context(tempfile.TemporaryDirectory()))
        context = tmp / "image"
        (context / "state/data").mkdir(parents=True)
        (context / "arm64").mkdir()
        linux = dict(os.environ, GOOS="linux", GOARCH="arm64", CGO_ENABLED="0")
        run("go", "build", "-o", context / "arm64/deviceplane", "./cmd/deviceplane", env=linux)
        run("go", "build", "-o", tmp / "dp-agent", "./cmd/dp-agent", env=linux)
        run("go", "build", "-o", tmp / "dpctl", "./cmd/dpctl")
        image = run(*DOCKER, "build", "-q", "--platform=linux/arm64",
                    "-f", "packaging/Dockerfile", context)
        remote = run(*SHELL, "mktemp", "-d", "/tmp/deviceplane.XXXXXXXX")
        check(re.fullmatch(r"/tmp/deviceplane\.[a-zA-Z0-9]{8}", remote), "Invalid temp path")
        binary = remote + "/dp-agent"
        cleanup.callback(run, *SHELL, "rmdir", remote)
        cleanup.callback(run, *SHELL, "rm", "-f", binary)
        with (tmp / "dp-agent").open("rb") as stream:
            run(*SHELL, "sh", "-c", f"cat > {binary} && chmod 700 {binary}", stdin=stream)
        container = run(*DOCKER, "run", "-d", "-p", "127.0.0.1::8080", image, "-simulate", "-listen-address", "0.0.0.0")
        cleanup.callback(run, *DOCKER, "rm", "-f", container)
        exercise(container, binary, tmp / "dpctl")


if __name__ == "__main__":
    main()
