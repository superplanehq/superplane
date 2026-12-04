"""Forward only runner audit records to a preconfigured Azure Monitor DCR."""

from datetime import datetime, timezone
import json
import os
from pathlib import Path
import signal
import sys
import threading
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener

LOG_DIRECTORY = Path("/var/log/superplane-audit")
CHECKPOINT = Path("/var/lib/superplane-audit/azure-offsets.json")
RESOURCE = "https://monitor.azure.com"


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class AzureMonitor:
    def __init__(self, config):
        self.opener = build_opener(ProxyHandler({}), NoRedirect())
        self.url = config["url"] + "?api-version=2023-01-01"
        query = urlencode({"api-version": "2018-02-01", "resource": RESOURCE,
                           "msi_res_id": config["identity"]})
        self.token_url = "http://169.254.169.254/metadata/identity/oauth2/token?" + query
        self.token = None
        self.refresh = 0

    def upload(self, records):
        if time.monotonic() >= self.refresh:
            request = Request(self.token_url, headers={"Metadata": "true"})
            with self.opener.open(request, timeout=2) as response:
                token = json.load(response)
            self.token = token["access_token"]
            self.refresh = time.monotonic() + max(0, int(token["expires_in"]) - 60)

        request = Request(self.url, json.dumps(records).encode(), headers={
            "Content-Type": "application/json", "Authorization": "Bearer " + self.token,
        })
        try:
            with self.opener.open(request, timeout=2):
                pass
        except HTTPError as error:
            if error.code == 401:
                self.refresh = 0
            raise


def batch(log_directory, offsets):
    """Read complete records, oldest rotation first. Save offsets only on success."""
    records = []
    positions = {}
    size = 0
    for name, copies in (("identity", 1), ("signals", 3)):
        paths = [log_directory / f"{name}.jsonl.{n}" for n in range(copies, 0, -1)]
        paths.append(log_directory / f"{name}.jsonl")
        for path in paths:
            try:
                stream = path.open("rb")
            except FileNotFoundError:
                continue
            with stream:
                # The descriptor retains its identity if rotation renames the file.
                stat = os.fstat(stream.fileno())
                key = f"{name}:{stat.st_ino}"
                if key in positions:
                    continue
                position = offsets.get(key, 0)
                if size < 384 * 1024:
                    position = position if position <= stat.st_size else 0
                    stream.seek(position)
                    while size < 384 * 1024 and len(records) < 256:
                        line = stream.readline()
                        if not line.endswith(b"\n"):
                            break
                        position = stream.tell()
                        size += len(line)
                        record = json.loads(line)
                        timestamp = record.get("time")
                        if timestamp is None:
                            epoch = record["audit_id"].split(":", 1)[0]
                            timestamp = datetime.fromtimestamp(float(epoch), timezone.utc).isoformat()
                        records.append({"TimeGenerated": timestamp, "RawData": line.decode().rstrip("\n")})
                positions[key] = position
    return records, positions


def publish(monitor, offsets):
    records, positions = batch(LOG_DIRECTORY, offsets)
    if records:
        monitor.upload(records)
        temp = CHECKPOINT.with_suffix(".tmp")
        temp.write_text(json.dumps(positions))
        temp.replace(CHECKPOINT)
    return positions, bool(records)


def main():
    config = json.loads(Path("/etc/superplane-azure-audit.json").read_text())
    offsets = json.loads(CHECKPOINT.read_text()) if CHECKPOINT.exists() else {}
    monitor = AzureMonitor(config)
    stop = threading.Event()
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    while True:
        final = stop.is_set()
        try:
            offsets, sent = publish(monitor, offsets)
            pause = 0 if sent else 1
        except (URLError, TimeoutError, OSError) as error:
            print(f"Azure runner audit export failed: {error}", file=sys.stderr)
            pause = 1
        if final and pause:
            return
        stop.wait(pause)


if __name__ == "__main__":
    main()
