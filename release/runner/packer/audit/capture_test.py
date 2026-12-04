import unittest

from capture import signal_events


class CaptureTest(unittest.TestCase):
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
