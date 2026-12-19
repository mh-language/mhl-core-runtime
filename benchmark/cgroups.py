"""Per-execution cgroup v2 accounting: the memory peak and CPU time of a whole process tree.

os.wait4 reports the peak RSS of the largest single process and the CPU of the descendants that
were waited for. MHL runs its model engine as an extension in a separate process, so those
numbers leave part of MHL's footprint out. On Linux every workflow process runs instead in a
fresh child cgroup of a delegated one (on AWS, the systemd unit the run was started in with
Delegate=yes), whose memory.peak and cpu.stat cover every process in it, reaped or not.

A fixed launcher puts the process in its cgroup: `sh -c 'echo $$ > procs && exec "$@"'`. The
shell writes its own pid and then execs the workflow, so the pid os.wait4 waits for is the
workflow's own. Its cost is measured once per run (benchmark.calibrate) and recorded in the
manifest; it is the same for every orchestrator. Writing to cgroup.procs waits for an RCU grace
period (25 to 100 ms on an idle EC2 machine) unless cgroup2 is mounted with `favordynmods`, which
aws/bootstrap.sh sets; the harness refuses to measure when the calibration finds that delay.
"""
import errno
from pathlib import Path
import os
import signal
from time import sleep

LAUNCHER = 'echo $$ > "$0" && exec "$@"'


class CgroupError(Exception):
    pass


class Meter:
    """The delegated cgroup root, and one child cgroup per process launched in it."""

    def __init__(self, root: Path):
        self.root = Path(root)
        self.count = 0

    def setup(self) -> None:
        """Moves every process out of the root into a `harness` leaf (cgroup v2 allows no
        process in a cgroup whose controllers are delegated to its children), then enables the
        memory and pids controllers for the children."""
        if not (self.root / "cgroup.controllers").exists():
            raise CgroupError(f"{self.root} is not a cgroup v2 directory")
        available = (self.root / "cgroup.controllers").read_text().split()
        if "memory" not in available:
            raise CgroupError(f"the memory controller is not delegated to {self.root} "
                              "(start the run with systemd-run -p Delegate=yes)")
        harness = self.root / "harness"
        harness.mkdir(exist_ok=True)
        wanted = " ".join("+" + c for c in ("memory", "pids") if c in available)
        # A process still in the root (one the unit forked after we read cgroup.procs) makes the
        # write fail with EBUSY: move again and retry until the root is empty.
        for _ in range(50):
            for pid in (self.root / "cgroup.procs").read_text().split():
                try:
                    (harness / "cgroup.procs").write_text(pid)
                except ProcessLookupError:
                    pass  # exited meanwhile
            try:
                (self.root / "cgroup.subtree_control").write_text(wanted)
                break
            except OSError as error:
                if error.errno != errno.EBUSY:
                    raise
                sleep(0.01)
        else:
            raise CgroupError(f"{self.root} never emptied: processes keep appearing in it")
        if not (harness / "memory.peak").exists():
            raise CgroupError("memory.peak is missing (Linux 5.19 or newer is required)")

    def new(self) -> Path:
        self.count += 1
        path = self.root / f"exec-{os.getpid()}-{self.count}"
        path.mkdir()
        return path

    @staticmethod
    def launcher(path: Path) -> list[str]:
        return ["/bin/sh", "-c", LAUNCHER, str(path / "cgroup.procs")]

    @staticmethod
    def read(path: Path) -> tuple[float, float]:
        """(memory peak in MB, CPU time in ms) of everything that ran in path."""
        peak = int((path / "memory.peak").read_text().split()[0])
        usage = 0
        for line in (path / "cpu.stat").read_text().splitlines():
            key, _, value = line.partition(" ")
            if key == "usage_usec":
                usage = int(value)
        return peak / 1e6, usage / 1000

    @staticmethod
    def sample(path: Path) -> tuple[float, float | None, float]:
        """(memory now in MB, anonymous memory now in MB, CPU so far in ms) of what runs in path:
        for a long-lived process (the MCP server), read before and after a measuring window."""
        current = int((path / "memory.current").read_text().split()[0])
        anon = None
        for line in (path / "memory.stat").read_text().splitlines():
            key, _, value = line.partition(" ")
            if key == "anon":
                anon = int(value)
                break
        usage = 0
        for line in (path / "cpu.stat").read_text().splitlines():
            key, _, value = line.partition(" ")
            if key == "usage_usec":
                usage = int(value)
        return current / 1e6, None if anon is None else anon / 1e6, usage / 1000

    @staticmethod
    def kill(path: Path) -> None:
        """Kills every process left in path: cgroup.kill (Linux 5.14+), else one by one."""
        try:
            (path / "cgroup.kill").write_text("1")
            return
        except FileNotFoundError:
            pass
        except OSError:
            return
        for pid in (path / "cgroup.procs").read_text().split():
            try:
                os.kill(int(pid), signal.SIGKILL)
            except ProcessLookupError:
                pass

    @classmethod
    def remove(cls, path: Path) -> None:
        cls.kill(path)
        for _ in range(100):  # a killed process leaves the cgroup asynchronously
            try:
                path.rmdir()
                return
            except OSError:
                sleep(0.01)


def parse_cpus(text: str | None) -> set[int] | None:
    """"0" or "1-3" or "0,2-3" → a set of CPU numbers; None stays None."""
    if not text:
        return None
    cpus = set()
    for part in text.split(","):
        low, _, high = part.partition("-")
        cpus.update(range(int(low), int(high or low) + 1))
    return cpus
