import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class ReplayResumeTest(unittest.TestCase):
    def test_checkpoint_without_findings_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            head = "b" * 40
            scope = output / "test-gpt-5.4-mini-2026-03-17-indexed"
            scope.mkdir()
            checkpoint = dict(head=head)
            (scope / "window.state").write_text(json.dumps(checkpoint))
            manifest = output / "manifest.json"
            manifest.write_text(json.dumps([
                dict(id="first", window="window", repo=directory, base="a" * 40, head=head),
            ]))
            # A runner given the same saved head exits successfully with no findings.
            runner = output / "runner"
            runner.write_text("#!/bin/sh\necho '[]'\n")
            runner.chmod(0o700)
            result = subprocess.run([
                sys.executable, "-B", str(Path(__file__).with_name("run.py")),
                str(runner), str(manifest), directory, "--phase", "test",
                "--strategy", "indexed", "--limit", "1",
            ], env=dict(os.environ, OPENAI_API_KEY="unused"), capture_output=True, text=True, timeout=10)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("Saved findings and PR state disagree for window", result.stderr)
            self.assertFalse((scope / "first.json").exists())
