"""Run against an in-memory R2 fixture only."""
from pathlib import Path
import runpy
import unittest

module = runpy.run_path(str(Path(__file__).with_name('retire-claude-mirror.py')))
retire, index = module['retire'], module['INDEX']
asset = 'claude-desktop/win32-x64-msix/Claude-' + 'a' * 40 + '.msix'
mac = 'claude-desktop/darwin-universal-dmg/Claude-' + 'c' * 40 + '.dmg'
protected = {'codex/old', 'connect/latest.json', 'connect/aibj-connect-darwin.zip',
             'claude-desktop/unknown', asset + '.bak', asset.replace('x64', 'x86')}


class Retirement(unittest.TestCase):
    def setUp(self):
        self.objects = {key: ('"' + 'a' * 32 + '-3"', 42) for key in protected | {index, asset, mac}}
        self.deleted = []
        self.fault = None

    def mock_r2(self, operation, *args):
        if operation == 'list-objects-v2':
            self.assertEqual(args, ('--prefix', 'claude-desktop/'))
            return {'Contents': [dict(Key=k, ETag=e, Size=s) for k, (e, s) in self.objects.items()]}
        key = args[1]
        self.assertNotIn(key, protected)
        if operation == 'copy-object':
            self.assertTrue(key.startswith('retired/v0.3.6/'))
            source = args[3].removeprefix(module['BUCKET'] + '/')
            self.assertEqual(args[4:], ('--copy-source-if-match', self.objects[source][0]))
            if self.fault == 'copy' and source == mac:
                raise RuntimeError('copy')
            self.objects[key] = ('new-etag', 42)
            if self.fault == 'changed' and source == asset:
                self.objects[asset] = ('"changed"', 42)
            return {'CopyObjectResult': {'ETag': 'new-etag'}}
        if operation == 'head-object':
            etag, size = self.objects[key]
            if self.fault == 'size' and key.endswith(mac):
                size -= 1
            return dict(ContentLength=size, ETag=etag)
        self.assertEqual(operation, 'delete-object')
        if self.fault == 'partial' and self.deleted:
            raise RuntimeError('partial')
        self.deleted.append(key)
        del self.objects[key]

    def test_only_legacy_paths_and_replay(self):
        retire(self.mock_r2)
        retire(self.mock_r2)
        self.assertEqual(self.deleted[0], index)
        self.assertCountEqual(self.deleted, [index, mac, asset])
        self.assertTrue(protected <= self.objects.keys())

    def test_abort_before_removing_index(self):
        for failure in ('copy', 'size', 'changed'):
            with self.subTest(reason=failure):
                self.setUp()
                self.fault = failure
                with self.assertRaises(RuntimeError):
                    retire(self.mock_r2)
                self.assertFalse(self.deleted)

    def test_partial_retirement_is_resumable(self):
        self.fault = 'partial'
        with self.assertRaises(RuntimeError):
            retire(self.mock_r2)
        self.assertEqual(self.deleted, [index])
        self.fault = None
        retire(self.mock_r2)
        self.assertCountEqual(self.deleted, [index, mac, asset])
        self.assertEqual(len(self.objects), len(protected) + 3)


if __name__ == '__main__':
    unittest.main()
