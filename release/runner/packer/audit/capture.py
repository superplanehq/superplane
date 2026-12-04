"""Send only signal syscall records and their target records to the exporters."""

import json
import logging
from logging.handlers import RotatingFileHandler
import os
from pathlib import Path
import re
import select
import signal
import sys
import threading
import time

AUDIT_HEADER = re.compile(r"\btype=(\w+) msg=audit\((\d+\.\d+:\d+)\): (.*)")
SIGNAL_KEY = re.compile(r'\bkey="?sp_signal_(a[12])"?(?:\s|$)')


def signal_events(lines, boot_id):
    pending = {}
    for line in lines:
        now = time.monotonic()
        # Some auditd versions do not dispatch EOE. Close idle events too.
        while pending:
            event_id = next(iter(pending))
            if pending[event_id][0] > now:
                break
            yield pending.pop(event_id)[1]

        match = AUDIT_HEADER.search(line)
        if not match:
            continue
        kind, event_id, fields = match.groups()
        if kind == "SYSCALL" and (key := SIGNAL_KEY.search(fields)):
            argument = re.search(rf"\b{key[1]}=([0-9a-f]+)\b", fields)
            if argument:
                if len(pending) >= 256:
                    yield pending.pop(next(iter(pending)))[1]
                pending[event_id] = (now + 0.2, {
                    "type": "signal", "boot_id": boot_id, "audit_id": event_id,
                    "signal": int(argument[1], 16), "records": [line],
                    "target_pids": [],
                })
        elif event_id in pending:
            event = pending[event_id][1]
            if kind == "EOE":
                del pending[event_id]
                yield event
            elif kind == "OBJ_PID" and (target := re.search(r"\bopid=(\d+)", fields)):
                if len(event["target_pids"]) < 128:
                    event["target_pids"].append(int(target[1]))
                    event["records"].append(line)
                else:
                    event["targets_truncated"] = True

    for _, event in pending.values():
        yield event


def audit_lines(stop):
    fd = sys.stdin.fileno()
    remainder = b""
    while True:
        if not select.select([fd], [], [], 0 if stop.is_set() else 0.2)[0]:
            if stop.is_set():
                return
            yield ""
            continue
        chunk = os.read(fd, 65536)
        if not chunk:
            return
        *lines, remainder = (remainder + chunk).split(b"\n")
        for line in lines:
            yield line.decode(errors="replace")


def main():
    os.umask(0o077)
    stop = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    # Auditd forwards reloads; this plugin has no configuration to reload.
    signal.signal(signal.SIGHUP, signal.SIG_IGN)
    signal.pthread_sigmask(signal.SIG_UNBLOCK, {signal.SIGTERM, signal.SIGHUP})
    boot_id = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
    log = RotatingFileHandler("/var/log/superplane-audit/signals.jsonl",
                              maxBytes=8 * 1024 * 1024, backupCount=3)
    logger = logging.getLogger("superplane-audit")
    logger.setLevel(logging.INFO)
    logger.addHandler(log)
    for event in signal_events(audit_lines(stop), boot_id):
        logger.info(json.dumps(event, separators=(",", ":")))


if __name__ == "__main__":
    main()
