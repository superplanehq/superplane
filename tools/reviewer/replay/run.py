"""Replay a frozen manifest through the local review adapter with a shared USD cap."""
import argparse
import concurrent.futures
from collections import defaultdict
import fcntl
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import threading
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODELS = {
    "gpt-5.4-mini-2026-03-17": (0.75, 0.075, 4.5),
    "gpt-5.4-2026-03-05": (2.5, 0.25, 15),
}


class Ledger:
    def __init__(self, directory, phase, limit):
        self.file = directory / "ledger.json"
        self.phase = phase
        self.limit = limit

    def update(self, change):
        with self.file.with_suffix(".lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            entries = json.loads(self.file.read_text()) if self.file.exists() else {}
            result = change(entries)
            temp = self.file.with_suffix(".tmp")
            temp.write_text(json.dumps(entries, indent=2))
            temp.replace(self.file)
            return result

    def reserve(self, amount):
        def insert(entries):
            if sum(item["usd"] for item in entries.values()) + amount > 50:
                return None
            if sum(item["usd"] for item in entries.values() if item["phase"] == self.phase) + amount > self.limit:
                return None
            ticket = secrets.token_hex(16)
            entries[ticket] = dict(phase=self.phase, usd=amount, pending=True)
            return ticket
        return self.update(insert)

    def settle(self, ticket, amount):
        self.update(lambda entries: entries[ticket].update(usd=amount, pending=False))


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *_args, **_kwargs):
        return None


def serve(key, secret, ledger):
    quota_exhausted = threading.Event()
    class Endpoint(BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def reply(self, status, data):
            self.send_response(status)
            self.end_headers()
            self.wfile.write(data)

        def do_POST(self):
            if self.path != "/v1/responses" or self.headers.get("Authorization") != "Bearer " + secret:
                self.reply(403, b"invalid evaluation request")
                return
            try:
                size = int(self.headers["Content-Length"])
                if not 0 < size < 2_000_000:
                    raise ValueError()
                data = self.rfile.read(size)
                body = json.loads(data)
                rate, cache, output = MODELS[body["model"]]
                limit = body["max_output_tokens"]
                if not 0 < limit <= 20000 or "tools" in body or body.get("store") is not False:
                    raise ValueError()
            except (ValueError, KeyError, TypeError):
                self.reply(400, b"invalid evaluation payload")
                return
            # Reserve uncached input using UTF-8 bytes plus a margin for API framing.
            if quota_exhausted.is_set():
                self.reply(402, b"provider quota exhausted")
                return
            ticket = ledger.reserve(((len(data) + 4096) * rate + limit * output) / 1e6)
            if ticket is None:
                self.reply(402, b"evaluation budget exhausted")
                return
            request = urllib.request.Request("https://api.openai.com/v1/responses", data, {
                "Authorization": "Bearer " + key, "Content-Type": "application/json",
            })
            try:
                with urllib.request.build_opener(NoRedirect()).open(request, timeout=360) as response:
                    raw = response.read(8 << 20)
            except urllib.error.HTTPError as error:
                if error.code == 429:
                    try:
                        code = json.loads(error.read(8192)).get("error", {}).get("code")
                    except (ValueError, TypeError, AttributeError):
                        code = None
                    if code in {"api_key_spend_limit_exceeded", "insufficient_quota", "billing_hard_limit_reached"}:
                        quota_exhausted.set()
                        ledger.settle(ticket, 0)
                        self.reply(402, b"provider quota exhausted")
                        return
                if error.code in {400, 401, 403, 404, 429}:
                    ledger.settle(ticket, 0)
                self.reply(error.code, b"provider rejected evaluation request")
                return
            except (OSError, ValueError):
                self.reply(502, b"provider connection failed")
                return
            try:
                usage = json.loads(raw)["usage"]
                cached = usage.get("input_tokens_details", {}).get("cached_tokens", 0)
                cost = ((usage["input_tokens"] - cached) * rate + cached * cache + usage["output_tokens"] * output) / 1e6
                ledger.settle(ticket, cost)
            except (ValueError, TypeError, KeyError):
                pass  # Keep the reservation if the provider did not report usage.
            self.reply(200, raw)

    return ThreadingHTTPServer(("127.0.0.1", 0), Endpoint)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("runner", type=Path)
    cli.add_argument("manifest", type=Path)
    cli.add_argument("output", type=Path)
    cli.add_argument("--key-file", type=Path, help="Optional dotenv file. Only the OPENAI_API_KEY entry is read.")
    cli.add_argument("--strategy", choices=["classic", "indexed"], required=True)
    cli.add_argument("--context-ranking", choices=["direct", "graph"], default="direct")
    cli.add_argument("--model", choices=MODELS, default=next(iter(MODELS)))
    cli.add_argument("--effort", choices=["low", "medium", "high"], default="low")
    cli.add_argument("--max-tokens", type=int, default=200000)
    cli.add_argument("--phase", required=True)
    cli.add_argument("--limit", type=float, required=True)
    cli.add_argument("--jobs", type=int, default=5)
    cli.add_argument("--select", default=".*", help="Run only IDs matching this full regular expression.")
    args = cli.parse_args()
    if not 0 < args.limit <= 50 or args.jobs < 1:
        cli.error("invalid phase budget or concurrency")
    key = os.environ.get("OPENAI_API_KEY", "")
    if not key and args.key_file:
        for line in args.key_file.read_text().splitlines():
            match = re.fullmatch(r"\s*(?:export\s+)?OPENAI_API_KEY\s*=\s*([^\s#]+)\s*(?:#.*)?", line)
            if match:
                key = match[1].strip("\"'")
                break
    if not key:
        cli.error("provide the approved OpenAI key")
    manifest = json.loads(args.manifest.read_text())
    selected = [case for case in manifest if re.fullmatch(args.select, case["id"])]
    ids = [case["id"] for case in selected]
    if not ids or len(ids) != len(set(ids)) or any(not re.fullmatch(r"[A-Za-z0-9._-]+", case) for case in ids):
        cli.error("expected distinct review IDs")
    groups = defaultdict(list)
    for case in selected:
        window = case.get("window") or case["id"]
        if not re.fullmatch(r"[A-Za-z0-9._-]+", window):
            cli.error("invalid PR window ID")
        groups[window].append(case)
    if any(len({(case["repo"], case["base"]) for case in cases}) != 1 for cases in groups.values()):
        cli.error("each PR window needs one repository and merge base")
    if any(not re.fullmatch(r"[a-f0-9]{40}", item[field]) for item in selected for field in ("base", "head")):
        cli.error("pin every base and head to a full Git commit ID")

    os.umask(0o077)
    args.output.mkdir(parents=True, exist_ok=True)
    scope = args.output / (args.phase + "-" + args.model + "-" + args.strategy + ("-graph" if args.context_ranking == "graph" else ""))
    if not re.fullmatch(r"[A-Za-z0-9_-]+", args.phase):
        cli.error("invalid phase name")
    scope.mkdir(exist_ok=True)
    secret = secrets.token_urlsafe(32)
    server = serve(key, secret, Ledger(args.output, args.phase, args.limit))
    threading.Thread(target=server.serve_forever, daemon=True).start()
    env = {name: os.environ[name] for name in ("PATH", "LANG", "TMPDIR") if name in os.environ}
    env.update(OPENAI_API_KEY=secret, SUPERPLANE_REVIEW_EVALUATION_URL=f"http://127.0.0.1:{server.server_port}/v1/responses")

    def review(case, state=None, window=None):
        target = scope / case["id"]
        findings_file = Path(str(target) + ".json")
        if findings_file.exists():
            return True
        if state and state.exists() and json.loads(state.read_text()).get("head") == case["head"]:
            raise ValueError("Review would skip the saved head for " + case["id"])
        review_input = Path(str(target) + ".input")
        review_input.write_text(json.dumps(case.get("input", {})))
        command = [
            str(args.runner.resolve()), "review", "--strategy", args.strategy,
            "--repo", case["repo"], "--base", case["base"], "--head", case["head"],
            "--input", str(review_input), "--model", args.model, "--effort", args.effort,
            "--max-tokens", str(args.max_tokens), "--context-ranking", args.context_ranking, "--trace",
        ]
        if state:
            command += ["--state", str(state), "--scope", window]
        else:
            command.append("--dry-run")
        with Path(str(target) + ".log").open("wb") as stderr:
            try:
                result = subprocess.run(command, env=env, stdout=subprocess.PIPE, stderr=stderr, timeout=900)
                if result.returncode == 0:
                    findings = json.loads(result.stdout)
                    if not isinstance(findings, list):
                        raise ValueError("expected findings list")
                    temporary = Path(str(target) + ".json.tmp")
                    temporary.write_bytes(result.stdout)
                    temporary.replace(findings_file)
                    print(case["id"], len(findings), flush=True)
                    return True
                print(case["id"], "failed", result.returncode, flush=True)
            except (subprocess.TimeoutExpired, ValueError) as error:
                print(case["id"], type(error).__name__, flush=True)

    def review_window(pair):
        window, cases = pair
        state = scope / (window + ".state") if any(case.get("window") for case in cases) else None
        completed = [case for case in cases if (scope / (case["id"] + ".json")).exists()]
        if state:
            has_checkpoint = state.exists()
            saved = json.loads(state.read_text()) if has_checkpoint else {}
            expected_head = completed[-1]["head"] if completed else None
            if (cases[:len(completed)] != completed or has_checkpoint != bool(completed)
                    or saved.get("head") != expected_head):
                raise ValueError("Saved findings and PR state disagree for " + window)
        for case in cases:
            if not review(case, state, window):
                break

    try:
        with concurrent.futures.ThreadPoolExecutor(args.jobs) as workers:
            list(workers.map(review_window, groups.items()))
    finally:
        server.shutdown()


if __name__ == "__main__":
    main()
