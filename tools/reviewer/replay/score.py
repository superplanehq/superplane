"""Score one adjudicated strategy, including missing reviews in planned recall."""
import argparse
from collections import Counter
import csv
import json
from pathlib import Path
import statistics


def ratio(numerator, denominator):
    return numerator / denominator if denominator else None


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("manifest", type=Path)
    cli.add_argument("labels", type=Path, help="Map each case ID to a list of {id, severity} reference defects.")
    cli.add_argument("output", type=Path, help="One run directory with one findings JSON file per case.")
    cli.add_argument("grades", type=Path, help="CSV with case,index,grade,target and one row per finding.")
    args = cli.parse_args()
    manifest = json.loads(args.manifest.read_text())
    labels = json.loads(args.labels.read_text())
    grades = {}
    with args.grades.open() as table:
        for row in csv.DictReader(table):
            key = row["case"], int(row["index"])
            if key in grades:
                raise ValueError(f"duplicate grade {key}")
            grades[key] = row
    case_ids = [case["id"] for case in manifest]
    if len(case_ids) != len(set(case_ids)) or set(case_ids) != set(labels):
        raise ValueError("manifest and label IDs must match")
    hits = completed = target_count = serious = serious_hits = 0
    classifications = Counter()
    seconds = []
    for case in case_ids:
        targets = {str(target["id"]): target["severity"].lower() for target in labels[case]}
        target_count += len(targets)
        serious_ids = {key for key, severity in targets.items() if severity in {"high", "critical", "p0", "p1"}}
        serious += len(serious_ids)
        output = args.output / (case + ".json")
        if not output.exists():
            continue
        seen = set()
        events = [
            json.loads(line) for line in (args.output / (case + ".log")).read_text().splitlines()
            if line.startswith("{")
        ]
        completed += not any(event.get("limited") or event.get("skipped", 0) for event in events)
        seconds.extend(event["elapsed"] for event in events if "elapsed" in event)
        for i, _ in enumerate(json.loads(output.read_text())):
            row = grades.pop((case, i))
            grade, target = row["grade"], row["target"]
            if grade == "target":
                if target not in targets or target in seen:
                    raise ValueError(f"invalid or duplicate target {case} {target}")
                seen.add(target)
            elif grade not in {"extra", "false", "uncertain", "low", "duplicate", "existing"} or target:
                raise ValueError(f"invalid grade {row}")
            classifications[grade] += 1
        hits += len(seen)
        serious_hits += len(seen & serious_ids)
    if grades:
        raise ValueError("some grades did not match a finding")
    precision = ratio(classifications["target"] + classifications["extra"], sum(classifications.values()))
    recall = ratio(hits, target_count)
    print(json.dumps({
        "planned": len(manifest), "complete": completed,
        "target_hits": hits, "targets": target_count, "serious_hits": serious_hits,
        "serious_targets": serious, "planned_recall": recall,
        "serious_planned_recall": ratio(serious_hits, serious),
        "precision": precision,
        "f1": ratio(2 * precision * recall, precision + recall) if precision and recall else None,
        "f2": ratio(5 * precision * recall, 4 * precision + recall) if precision and recall else None,
        "p50_seconds": statistics.median(seconds) if seconds else None,
        "p95_seconds": sorted(seconds)[(95 * len(seconds) + 99) // 100 - 1] if seconds else None,
        "grades": classifications,
    }, indent=2))


if __name__ == "__main__":
    main()
