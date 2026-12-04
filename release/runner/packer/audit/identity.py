"""Snapshot the systemd MainPID without reading the runner's environment."""

from datetime import datetime, timezone
import json
import os
from pathlib import Path
import sys


def main(pid):
    proc = Path("/proc") / str(pid)
    executable = (proc / "exe").readlink()
    if str(executable) != "/usr/local/bin/superplane-runner":
        raise RuntimeError(f"unexpected runner executable for PID {pid}: {executable}")

    stat = (proc / "stat").read_text().rsplit(") ", 1)[1].split()
    config = Path("/etc/superplane-runner-audit.json")
    identity = json.loads(config.read_text()) if config.exists() else {}
    identity.update({
        "type": "runner_identity", "time": datetime.now(timezone.utc).isoformat(),
        "boot_id": Path("/proc/sys/kernel/random/boot_id").read_text().strip(),
        "pid": pid, "tgid": pid, "pgid": int(stat[2]), "start_ticks": int(stat[19]),
        "clock_ticks_per_second": os.sysconf("SC_CLK_TCK"),
        "executable": str(executable),
    })
    path = Path("/var/log/superplane-audit/identity.jsonl")
    if path.exists() and path.stat().st_size >= 1024 * 1024:
        path.replace(path.with_suffix(".jsonl.1"))
    os.umask(0o077)
    with path.open("a") as log:
        log.write(json.dumps(identity, separators=(",", ":")) + "\n")


if __name__ == "__main__":
    main(int(sys.argv[1]))
