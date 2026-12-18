"""Local, read-only review. Only the caller owns publication and PR identity."""
import argparse
import fcntl
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

from .context import Context
from .model import Client, DEFAULT_MODEL, PRIORITIES, record, redact


def batches(patches):
    batch = {}
    size = 0
    for path, patch in patches.items():
        if len(patch) > 120000:
            raise ValueError("A patch exceeds the context limit. Split the review.")
        if size + len(patch) > 120000:
            yield batch
            batch, size = {}, 0
        batch[path] = patch
        size += len(patch)
    if batch:
        yield batch


def output(item):
    return {key: item[key] for key in ("priority", "title", "file", "start_line",
                                       "end_line", "description", "suggestion")}


def checked_verdicts(result, count):
    verdicts = sorted(result["verdicts"], key=lambda v: v["index"])
    if [v["index"] for v in verdicts] != list(range(count)):
        raise ValueError("Incomplete or duplicate verification")
    return verdicts


def evidence_line(context, item, verdict, threshold):
    path, line, end = item["file"], item["start_line"], item["end_line"]
    priority = verdict["priority"]
    if priority > threshold or verdict["confidence"] != "high":
        return None
    if not re.fullmatch(r"[a-z0-9][a-z0-9-]{2,119}", item["root"]):
        return None
    if not all(item[key].strip() for key in ("title", "description")) or not verdict["reason"].strip():
        return None
    quote = verdict["quote"].strip()
    if not quote or path not in context.pr or not 1 <= line <= end <= len(context.sources(path)):
        return None
    allowed = context.pr[path]
    if priority != "P0":
        allowed = allowed & context.changed.get(path, set())
    matches = [n for n in range(line, end + 1)
               if n in allowed and context.sources(path)[n - 1].strip() == quote]
    return matches[0] if len(matches) == 1 else None


def decide(context, issues, candidates, checks, verdicts, threshold):
    fresh = {}
    for index, (item, verdict) in enumerate(zip(candidates + checks, verdicts)):
        decision = verdict["decision"]
        if index >= len(candidates):
            quote = verdict["quote"].strip()
            path = item["file"]
            if decision == "fixed" and verdict["confidence"] == "high" and quote and any(
                context.sources(path)[n - 1].strip() == quote for n in context.changed[path]
            ):
                item["status"] = "resolved"
            continue
        if decision not in ("report", "regression"):
            continue
        line = evidence_line(context, item, verdict, threshold)
        if not line:
            continue
        root = verdict["prior"] or item["root"]
        prior = issues.get(root)
        if prior:
            if prior["status"] == "open" or decision != "regression":
                continue
            if line not in context.changed.get(item["file"], set()):
                continue
        elif verdict["prior"] or decision == "regression":
            continue
        if root in fresh and fresh[root]["priority"] <= verdict["priority"]:
            continue
        fresh[root] = dict(item, root=root, priority=verdict["priority"], status="open",
                           start_line=line, end_line=line, suggestion=verdict["suggestion"])
    issues.update(fresh)
    return [output(item) for item in fresh.values()]


def review(context, issues, args, client):
    graph = args.graph
    if graph is not None and (
        not isinstance(graph, dict) or graph.get("base") != context.previous or graph.get("head") != context.head
        or not isinstance(graph.get("text"), str) or not 0 < len(graph["text"]) <= 48000
    ):
        raise ValueError("Expected review context for this comparison with up to 48000 characters")
    context.collect({item["file"] for item in issues.values()})
    for item in issues.values():
        if item["status"] == "open" and item["file"] in context.deleted:
            item["status"] = "removed"
    checks = [item for item in issues.values()
              if item["status"] == "open" and item["file"] in context.changed]
    if not context.patches and not checks:
        return []
    history = [{k: issue[k] for k in ("root", "file", "description", "status")} for issue in issues.values()]
    common = {"intent": args.intent, "history": history, "conventions": context.conventions()}
    if args.graph:
        common["code_graph"] = args.graph["text"]
    candidates = []
    for batch in batches(context.patches):
        response = client.ask("candidates", dict(common, patches=batch, head=context.surroundings(batch)))
        candidates.extend(response["candidates"])
    return verify(context, issues, args.threshold, client, common, candidates, checks)


def verify(context, issues, threshold, client, common, candidates, checks):
    items = candidates + checks
    if not items:
        return []
    evidence = context.verify_context(items)
    relevant = {i["file"] for i in items}
    evidence["patches"] = {p: patch for p, patch in context.patches.items() if p in relevant}
    if any(i["priority"] == "P0" and i["file"] not in context.changed for i in candidates):
        evidence["new_edits"] = context.patches
    evidence["items"] = [dict(item, kind="candidate" if i < len(candidates) else "check", index=i)
                         for i, item in enumerate(items)]
    result = client.ask("verdicts", dict(common, **evidence))
    verdicts = checked_verdicts(result, len(items))
    return decide(context, issues, candidates, checks, verdicts, threshold)


def save(path, state):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as file:
        json.dump(state, file, indent=2)
        file.flush()
        os.fsync(file.fileno())
    os.replace(file.name, path)


def run(argv, *, executor=None, emit=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", default=".")
    parser.add_argument("--base", required=True)
    parser.add_argument("--head", default="HEAD")
    parser.add_argument("--state", type=Path)
    parser.add_argument("--scope", help="stable repository and PR identity")
    parser.add_argument("--dismiss", action="append", default=[])
    parser.add_argument("--input", type=Path, help="JSON with intent and optional revision-bound context")
    parser.add_argument("--model", default=DEFAULT_MODEL)
    parser.add_argument("--effort", choices=["low", "medium", "high"], default="medium")
    parser.add_argument("--threshold", choices=PRIORITIES, default="P2")
    parser.add_argument("--max-tokens", type=int, default=200000)
    parser.add_argument("--dry-run", action="store_true", help="read state without advancing it")
    args = parser.parse_args(argv)
    data = json.loads(args.input.read_text()) if args.input else {}
    if not isinstance(data, dict) or not isinstance(data.get("intent", ""), str):
        raise ValueError("Expected a JSON object with optional intent text")
    args.intent = data.get("intent", "")[:6000]
    args.graph = data.get("context")
    if not args.state:
        if args.dismiss:
            parser.error("Dismissing a finding requires state")
        return execute(args, executor, emit)
    if not args.scope:
        parser.error("State requires --scope")
    with open(str(args.state) + ".lock", "a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        return execute(args, executor, emit)


def execute(args, executor, emit):
    state = {"version": 1, "scope": args.scope, "head": None, "issues": []}
    if args.state and args.state.exists():
        state = json.loads(args.state.read_text())
        if state["scope"] != args.scope or state["version"] != 1:
            raise ValueError("Review state does not match scope or version")
    issues = {item["root"]: item for item in state["issues"]}
    for root in args.dismiss:
        if root not in issues:
            raise ValueError("Unknown dismissal ID")
        issues[root]["status"] = "dismissed"
    context = Context(args.repo, args.base, args.head, state["head"])
    if state["head"] and state.get("base") != context.base:
        raise ValueError("The merge base changed. Use a fresh review state.")
    client = Client(args.model, args.max_tokens, args.effort, executor)
    findings = [] if context.head == state["head"] else review(context, issues, args, client)
    findings.sort(key=lambda f: (f["priority"], f["file"], f["start_line"]))
    if emit:
        emit(findings)
    if args.state and not args.dry_run:
        save(args.state, dict(state, base=context.base, head=context.head, issues=list(issues.values())))
    return findings


def main():
    started = time.monotonic()

    def emit(findings):
        record(elapsed=round(time.monotonic() - started, 3))
        print(json.dumps(findings, indent=2), flush=True)

    try:
        run(sys.argv[1:], emit=emit)
    except (subprocess.TimeoutExpired, OSError, ValueError, KeyError, TypeError, TimeoutError) as error:
        record(error=redact(str(error)) if type(error) is ValueError else type(error).__name__)
        sys.exit(1)


if __name__ == "__main__":
    main()
