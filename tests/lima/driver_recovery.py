"""Run a two-boot kernel module recovery test in a fresh native Lima VM."""
import os
from pathlib import Path
import secrets
import subprocess
import tarfile
import tempfile

from run import LIMA, ROOT

HERE = Path(__file__).resolve().parent
PREPARE = """
set -eu
apt-get -qq update
DEBIAN_FRONTEND=noninteractive apt-get -qq install -y --no-install-recommends \
    build-essential linux-headers-$(uname -r) kmod openssl
mkdir -m700 /root/dp-test
"""
# The wrapper blocks after real removal. Check the marker while the agent
# is still waiting for rmmod, then return control to the Mac for a hard stop.
FIRST = """
set -eu
cd /root/dp-test
unshare --mount --propagation private bash driver-guest.sh first </dev/null >test.log 2>&1 &
pid=$!
trap 'cat test.log' EXIT
for i in {1..300}; do
    kill -0 "$pid" || exit 1
    if test -f /run/dp-power-cut; then pgrep -x dp-agent >/dev/null; exit 0; fi
    sleep 1
done
exit 1
"""


def payload(tmp):
    linux = dict(os.environ, GOOS="linux", GOARCH="arm64", CGO_ENABLED="0")
    subprocess.run(["go", "build", "-o", str(tmp) + "/", "./cmd/dp-agent", "./cmd/dpctl", "./tests/fixturemanager"],
                   env=linux, cwd=ROOT, check=True, timeout=180)
    archive = tmp / "test.tar"
    with tarfile.open(archive, "w") as out:
        for path in (tmp / "dp-agent", tmp / "dpctl", tmp / "fixturemanager", HERE / "driver-guest.sh",
                     HERE / "inject.sh", ROOT / "tests/qemu/Makefile",
                     ROOT / "tests/qemu/dp_fixture.c"):
            out.add(path, arcname=path.name)
    return archive


def lima(*args, **kwargs):
    subprocess.run([LIMA, "--tty=false", *args], check=True, timeout=900, **kwargs)


def main():
    vm = "dp-driver-test-" + secrets.token_hex(4)
    shell = ["shell", "--workdir=/tmp", vm, "sudo", "-n"]
    with tempfile.TemporaryDirectory() as tmp:
        archive = payload(Path(tmp))
        lima("create", "--name=" + vm, HERE / "driver.yaml")
        try:
            lima("start", vm)
            lima(*shell, "bash", "-ec", PREPARE)
            with archive.open("rb") as stream:
                lima(*shell, "tar", "-xf", "-", "-C", "/root/dp-test", stdin=stream)
            lima(*shell, "bash", "-ec", FIRST)
            print("Forcing power loss after module removal", flush=True)
            lima("stop", "--force", vm)
            lima("start", vm)
            lima(*shell, "bash", "/root/dp-test/driver-guest.sh", "reboot")
        finally:
            lima("delete", "--force", vm)


if __name__ == "__main__":
    main()
