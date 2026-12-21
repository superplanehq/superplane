"""Freeze a 50-PR ReviewBench sample without putting its labels in model inputs."""
import argparse
from collections import defaultdict, deque
import hashlib
import json
from pathlib import Path
import re
import tarfile

REVISION = "64281f31df0863f584544d481463d9efe14d8dfb"


def read_bundle(bundle):
    prefix = "ReviewBench-" + REVISION + "/"
    with tarfile.open(bundle) as archive:
        rows = json.load(archive.extractfile(prefix + "corpus/manifest.json"))
        targets = {}
        for member in archive:
            if member.name.startswith(prefix + "golden/") and member.name.endswith(".json"):
                row = json.load(archive.extractfile(member))
                targets[row["pr_key"]] = [f for f in row["findings"] if f["tp_fp"] == "tp"]
    return rows, targets


def sample(rows, targets):
    groups = defaultdict(deque)
    def ordering(row):
        return hashlib.sha256(("superplane-reviewer-v1:" + row["pr_url"]).encode()).digest()

    for row in sorted(rows, key=ordering):
        delta = row["lines_added"] + row["lines_removed"]
        size = "small" if delta <= 100 else "medium" if delta <= 400 else "large"
        key = row["nwo"].replace("/", "_") + f"_{row['pr_number']}-{row['head'][:8]}"
        if key not in targets:
            raise ValueError("missing ReviewBench label for " + key)
        groups[(row["language"] or "", size)].append((row, key))

    order = []
    while any(groups.values()):
        for group in sorted(groups):
            if groups[group]:
                order.append(groups[group].popleft())

    selected = []
    high = 0
    repos = set()

    def add(row, key):
        selected.append((row, key))
        repos.add(row["nwo"])

    for row, key in order:
        serious = sum(f["severity"] == "high" for f in targets[key])
        if row["nwo"] not in repos and serious:
            add(row, key)
            high += serious
            if high >= 20:
                break
    for row, key in order:
        if row["nwo"] not in repos:
            add(row, key)
        if len(selected) == 50:
            break
    if len(selected) != 50 or high < 20:
        raise ValueError("could not meet holdout size and severity coverage")
    return selected


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("archive", type=Path)
    cli.add_argument("directory", type=Path)
    args = cli.parse_args()
    rows, targets = read_bundle(args.archive)
    selected = sample(rows, targets)
    args.directory.mkdir(parents=True, exist_ok=True, mode=0o700)
    cases = []
    labels = {}
    for row, key in selected:
        if not re.fullmatch(r"[-a-zA-Z0-9_.]+", key):
            raise ValueError("invalid public case ID")
        cases.append({
            "id": key, "url": row["pr_url"], "mirror": "https://github.com/review-bench/" + row["nwo"].replace("/", "_") + ".git",
            "repo": str((args.directory / "objects" / key).resolve()), "base": row["base"], "head": row["head"],
            "input": {"intent": row["title"] + "\n\n" + (row["body"] or "")},
        })
        labels[key] = [dict(id=str(i), **finding) for i, finding in enumerate(targets[key])]
    (args.directory / "manifest.json").write_text(json.dumps(cases, indent=2))
    (args.directory / "labels.json").write_text(json.dumps(labels, indent=2))
    serious = sum(f["severity"] == "high" for findings in labels.values() for f in findings)
    print(f"Froze {len(cases)} distinct repositories with {serious} high-severity references.")


if __name__ == "__main__":
    main()
