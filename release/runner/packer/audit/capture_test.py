import json
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest

from capture import signal_events


class CaptureTest(unittest.TestCase):
    def test_daemon_signals_preserve_capture(self):
        # Run the real plugin with only its filesystem destinations replaced.
        script = '''
import logging
import sys
from unittest.mock import patch
import capture
with patch("capture.Path.read_text", return_value="boot-1"), patch(
    "capture.RotatingFileHandler", return_value=logging.FileHandler(sys.argv[1])
):
    capture.main()
'''
        syscall = ('type=SYSCALL msg=audit(123.001:9): success=yes exit=0 '
                   'a0=2a a1=f pid=19 uid=0 exe="/usr/bin/kill" key="sp_signal_a1"\n')
        for received in (signal.SIGTERM, signal.SIGHUP):
            with self.subTest(signal=received), tempfile.TemporaryDirectory() as directory:
                log = Path(directory) / 'signals.jsonl'
                process = subprocess.Popen(
                    [sys.executable, '-B', '-u', '-c', script, str(log)],
                    cwd=Path(__file__).parent, stdin=subprocess.PIPE,
                    stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                )
                try:
                    # A complete event confirms that startup and pipe reads work.
                    process.stdin.write((syscall + 'type=EOE msg=audit(123.001:9): \n').encode())
                    process.stdin.flush()
                    deadline = time.monotonic() + 5
                    while not log.exists() or not log.read_text():
                        self.assertIsNone(process.poll(), 'capture exited during startup')
                        self.assertLess(time.monotonic(), deadline, 'capture did not start')
                        time.sleep(0.01)

                    pending = syscall.replace('123.001:9', '123.002:10')
                    if received == signal.SIGTERM:
                        process.stdin.write(pending.encode())
                        process.stdin.flush()
                        process.send_signal(received)
                        process.wait(timeout=5)
                        _, errors = process.communicate(timeout=5)
                    else:
                        process.send_signal(received)
                        _, errors = process.communicate(pending.encode(), timeout=5)
                    self.assertEqual(process.returncode, 0, errors.decode())
                    self.assertEqual(
                        [json.loads(line)['audit_id'] for line in log.read_text().splitlines()],
                        ['123.001:9', '123.002:10'],
                    )
                finally:
                    if process.poll() is None:
                        process.kill()
                    process.communicate()

    def test_preserves_target_records_without_shipping_command_lines(self):
        syscall = ('type=SYSCALL msg=audit(123.001:9): arch=c000003e syscall=424 '
                   'success=yes exit=0 a0=3 a1=f pid=19 uid=0 exe="/usr/bin/python3" key="sp_signal_a1"')
        first_target = 'type=OBJ_PID msg=audit(123.001:9): opid=42 ocomm="runner"'
        other_target = 'type=OBJ_PID msg=audit(123.001:10): opid=77 ocomm="unrelated"'
        last_target = 'type=OBJ_PID msg=audit(123.001:9): opid=43 ocomm="runner"'
        events = list(signal_events([
            syscall, first_target, other_target, last_target,
            'type=PROCTITLE msg=audit(123.001:9): proctitle=sensitive-command-line',
            'type=EOE msg=audit(123.001:9): ',
        ], 'boot-1'))
        self.assertEqual(events, [{
            'type': 'signal', 'boot_id': 'boot-1', 'audit_id': '123.001:9', 'signal': 15,
            'records': [syscall, first_target, last_target], 'target_pids': [42, 43],
        }])


if __name__ == '__main__':
    unittest.main()
