"""Stop the first guest abruptly at the serial checkpoint, then boot the same disk."""
import subprocess
import sys
import threading


def boot(phase, expected):
    args = sys.argv[1:] + ["-append", f"console=ttyS0 quiet panic=1 dp_test={phase}"]
    with subprocess.Popen(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                          stdin=subprocess.DEVNULL, text=True, errors="replace") as vm:
        timeout = threading.Timer(120, vm.kill)
        timeout.start()
        try:
            for line in vm.stdout:
                print(line, end="", flush=True)
                if line.strip() == expected:
                    vm.kill()
                    vm.wait()
                    return
                if "DP_TEST_FAIL" in line:
                    break
            raise SystemExit(f"Guest failed to reach {expected}")
        finally:
            timeout.cancel()
            if vm.poll() is None:
                vm.kill()


boot("first", "DP_POWER_CUT")
boot("second", "DP_REBOOT_PASS")
print("DevicePlane QEMU integration passed")
