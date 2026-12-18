"""Read immutable Git objects. Never check out or run code from the pull request."""
from functools import lru_cache
from pathlib import PurePosixPath
import os
import re
import subprocess

from .model import record

HUNK = re.compile(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@")
PRIVATE = re.compile(r"(^|/)(\.env(?:\..*)?|\.npmrc|\.netrc|id_rsa|credentials.*|.*\.(?:pem|key|p12))$", re.I)


def safe_path(path):
    return not path.startswith(("/", ":")) and ".." not in PurePosixPath(path).parts


def ranges(patch, length):
    lines = set()
    for line in patch.splitlines():
        match = HUNK.match(line)
        if not match:
            continue
        start, count = int(match[1]), int(match[2] or 1)
        if count:
            lines.update(range(start, start + count))
        elif length:
            lines.add(min(start + 1, length))
    return lines


def numbered(patch):
    result = []
    number = None
    for line in patch.splitlines():
        match = HUNK.match(line)
        if match:
            number = int(match[1])
            result.append(line)
        elif number is not None and line.startswith(("+", " ")):
            result.append(f"{number}{line}")
            number += 1
        elif number is not None and line.startswith("-"):
            result.append(line)
    return "\n".join(result)


class Context:
    def __init__(self, repo, base, head, previous):
        self.repo = repo
        self.head = self.commit(head)
        self.base = self.git("merge-base", self.commit(base), self.head).strip()
        self.previous = self.commit(previous) if previous else self.base
        if previous and self.previous != self.head:
            ancestor = self.git("merge-base", self.previous, self.head).strip()
            if ancestor != self.previous:
                raise ValueError("Stale or divergent revision. Use fresh state after rewriting history.")
        self.changed = {}
        self.paths = set()
        self.deleted = set()
        self.pr = {}
        self.patches = {}
        self.sources = lru_cache(maxsize=64)(self.source)

    def git(self, *args, allow_empty=False):
        result = subprocess.run(["git", "--literal-pathspecs", "-C", self.repo, *args],
                                env={"PATH": os.environ["PATH"], "GIT_CONFIG_NOSYSTEM": "1",
                                     "GIT_CONFIG_GLOBAL": os.devnull, "GIT_NO_REPLACE_OBJECTS": "1",
                                     "GIT_NO_LAZY_FETCH": "1", "LC_ALL": "C"},
                                capture_output=True, timeout=60)
        if result.returncode and not (allow_empty and result.returncode == 1):
            raise ValueError(f"Git {args[0]} failed. Check repository history and revision IDs.")
        return result.stdout.decode("utf-8", "replace")

    def commit(self, ref):
        return self.git("rev-parse", "--verify", "--end-of-options", ref + "^{commit}").strip()

    def source(self, path):
        if PRIVATE.search(path):
            return []
        return self.git("cat-file", "blob", self.head + ":" + path).splitlines()

    def diff(self, base, *options):
        return self.git("diff", "--no-ext-diff", "--no-textconv", "--no-renames",
                        "--no-color", base, self.head, *options)

    def collect(self, tracked):
        # A merge can bring in unrelated upstream changes. Only expose PR paths for discovery.
        self.paths = set(self.diff(self.base, "--name-only", "-z").split("\0")) - {""}
        delta = self.diff(self.previous, "--name-only", "-z").split("\0")
        skipped = 0
        for path in filter(None, delta):
            if path not in self.paths and path not in tracked:
                continue
            if PRIVATE.search(path):
                skipped += 1
                continue
            patch = self.diff(self.previous, "-U8", "--", path)
            if "\n@@ " not in patch:
                skipped += 1
                continue
            if not self.git("ls-tree", self.head, "--", path).startswith("100"):
                self.deleted.add(path)
                skipped += 1
                continue
            length = len(self.sources(path))
            if not length:
                skipped += 1
                continue
            edits = ranges(self.diff(self.previous, "-U0", "--", path), length)
            self.changed[path] = edits
            if path in self.paths:
                self.pr[path] = ranges(self.diff(self.base, "-U0", "--", path), length)
            if path in self.pr and self.pr[path] & edits:
                self.patches[path] = numbered(patch)
        record(head=self.head, base=self.base, previous=self.previous,
               files=len(self.patches), skipped=skipped)
        if skipped and not self.patches and not (self.deleted & tracked):
            raise ValueError("No eligible text changes to review")

    def conventions(self):
        result = {}
        paths = {"AGENTS.md", "go.mod"}
        for file in self.patches:
            if file.endswith((".ts", ".tsx")):
                for parent in PurePosixPath(file).parents:
                    paths.update(str(parent / name) for name in ("tsconfig.json", "tsconfig.app.json"))
        entries = self.git("ls-tree", "-z", self.head, "--", *sorted(paths))
        for entry in entries.split("\0"):
            if not entry.startswith("100"):
                continue
            path = entry.split("\t", 1)[1]
            source = "\n".join(self.sources(path))
            if path == "AGENTS.md":
                source = "\n".join(line for line in source.splitlines()
                                   if re.search("never|avoid|do not|must|migration", line, re.I))[:2500]
            else:
                source = source[:1200 if path.endswith(".json") else 100]
            result[path] = source
        return result

    def surroundings(self, paths):
        # Give small changes enough context to trace a complete request or job.
        budget = 40000
        excerpts = {}
        for path in sorted(paths, key=lambda p: (bool(re.search(r"test|spec", p)), len(paths[p]))):
            if budget < 1200:
                break
            source = self.sources(path)
            if len(source) <= 700 and len(paths[path]) < 4000:
                start, end = 0, len(source)
            else:
                start = max(0, min(self.changed[path]) - 45)
                end = start + 110
            text = "\n".join(source[start:end])[:budget]
            excerpts[f"{path}:{start + 1}"] = text
            budget -= len(text)
        return excerpts

    def verify_context(self, items):
        excerpts = {}
        symbols = set()
        for item in items:
            path = item["file"]
            if (item["priority"] == "P0" and path in self.paths and path not in self.pr
                    and not PRIVATE.search(path) and self.git("ls-tree", self.head, "--", path).startswith("100")):
                self.pr[path] = ranges(self.diff(self.base, "-U0", "--", path), len(self.sources(path)))
            if path in self.changed or path in self.pr:
                source = self.sources(path)
                line = item["start_line"]
                # A one-line config edit can change the behavior of much later steps.
                small = len(source) <= 700 and len(self.patches.get(path, "")) < 4000
                lo, hi = (0, len(source)) if small else (max(0, line - 65), min(len(source), line + 65))
                excerpts[f"{path}:{lo + 1}"] = "\n".join(
                    f"{i + 1} {source[i]}" for i in range(lo, hi)
                )[:40000 if small else 12000]
            symbols.update(s for s in item["symbols"][:3] if re.fullmatch(r"[A-Za-z_]\w{5,79}", s))
        hits = []
        for symbol in sorted(symbols)[:12]:
            matches = self.git("grep", "-I", "-n", "-F", "-w", "-e", symbol, self.head,
                               "--", allow_empty=True)
            for match in sorted(matches.splitlines(), key=lambda line: (
                    not re.search(r"\b(func|function|def|class)\b", line), "test" in line.lower()))[:60]:
                path, _, line = match[len(self.head) + 1:].partition(":")
                if not safe_path(path) or PRIVATE.search(path) or PurePosixPath(path).suffix not in (
                        ".go", ".tsx", ".ts", ".js", ".py", ".rb", ".rs", ".java", ".sql", ".proto"):
                    continue
                hits.append(f"{path}:{line[:240]}")
                if len(hits) >= 50:
                    return {"head": excerpts, "references": hits}
        return {"head": excerpts, "references": hits}
