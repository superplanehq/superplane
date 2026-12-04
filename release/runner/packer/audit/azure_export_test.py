import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch
from urllib.error import URLError

from azure_export import batch, publish


class AzureBatchTest(unittest.TestCase):
    def test_failed_upload_keeps_records_for_retry(self):
        with tempfile.TemporaryDirectory() as directory:
            directory = Path(directory)
            checkpoint = directory / 'azure-offsets.json'
            (directory / 'signals.jsonl').write_text('{"audit_id":"123.001:1"}\n')
            monitor = Mock()
            monitor.upload.side_effect = [URLError('offline'), None]
            with patch('azure_export.LOG_DIRECTORY', directory), patch('azure_export.CHECKPOINT', checkpoint):
                with self.assertRaises(URLError):
                    publish(monitor, {})
                self.assertFalse(checkpoint.exists())

                offsets, sent = publish(monitor, {})
                self.assertTrue(sent)
                self.assertEqual(json.loads(checkpoint.read_text()), offsets)
                self.assertEqual(publish(monitor, offsets), (offsets, False))
                self.assertEqual(monitor.upload.call_count, 2)
                self.assertEqual(monitor.upload.call_args_list[0], monitor.upload.call_args_list[1])

    def test_rotation_and_partial_write_keep_unread_records(self):
        with tempfile.TemporaryDirectory() as directory:
            directory = Path(directory)
            log = directory / 'signals.jsonl'
            log.write_text('{"audit_id":"123.001:1"}\n')
            first, offsets = batch(directory, {})
            self.assertEqual(first, [{
                'TimeGenerated': '1970-01-01T00:02:03.001000+00:00',
                'RawData': '{"audit_id":"123.001:1"}',
            }])

            log.rename(directory / 'signals.jsonl.1')
            log.write_text('{"audit_id":"124.001:2"}')
            self.assertEqual(batch(directory, offsets)[0], [])
            with log.open('a') as stream:
                stream.write('\n')
            next_records, _ = batch(directory, offsets)
            self.assertEqual([json.loads(record['RawData']) for record in next_records], [
                {'audit_id': '124.001:2'},
            ])


if __name__ == '__main__':
    unittest.main()
