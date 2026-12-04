import json
from pathlib import Path
import tempfile
import unittest

from azure_export import batch


class AzureBatchTest(unittest.TestCase):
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
