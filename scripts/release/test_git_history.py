"""Exercise snapshot merges and hotfix detection with real Git history."""
import os
import subprocess
import tempfile
from pathlib import Path
from unittest import TestCase


class ReleaseHistoryTest(TestCase):
    def test_three_merge_commits_preserve_history_and_snapshot(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            env = os.environ | {'GIT_AUTHOR_NAME': 'Test', 'GIT_AUTHOR_EMAIL': 'test@example.invalid',
                                'GIT_COMMITTER_NAME': 'Test', 'GIT_COMMITTER_EMAIL': 'test@example.invalid'}
            def git(*args):
                return subprocess.run(['git', *args], cwd=root, env=env, check=True,
                                      capture_output=True, text=True).stdout.strip()
            def commit(path, content):
                (root / path).write_text(content)
                git('add', path)
                git('commit', '-m', content)
                return git('rev-parse', 'HEAD')
            git('init', '-b', 'main')
            commit('base', 'baseline')
            git('switch', '-c', 'develop')
            prepared = commit('change-1', 'change 1')
            for sequence in range(1, 4):
                with self.subTest(sequence=sequence):
                    git('switch', 'develop')
                    branch = f'deploy/2026-11-26.{sequence}'
                    self.assertEqual(git('diff', '--name-only', f'main...{prepared}'), f'change-{sequence}')
                    merge_base = git('merge-base', 'main', prepared)
                    self.assertEqual(git('rev-parse', 'main^{tree}'), git('rev-parse', f'{merge_base}^{{tree}}'))
                    git('branch', branch, prepared)
                    pending_file = f'change-{sequence + 1}'
                    next_snapshot = commit(pending_file, f'change {sequence + 1}')
                    git('switch', 'main')
                    git('merge', '--no-ff', '-m', f'release {sequence}', branch)
                    self.assertEqual(git('rev-parse', 'HEAD^2'), prepared)
                    self.assertEqual(git('rev-parse', 'HEAD^{tree}'), git('rev-parse', f'{prepared}^{{tree}}'))
                    self.assertFalse((root / pending_file).exists())
                    self.assertEqual(git('log', '--format=%s', 'HEAD..develop'), f'change {sequence + 1}')
                    prepared = next_snapshot

            commit('hotfix', 'main-only hotfix')
            merge_base = git('merge-base', 'main', 'develop')
            self.assertNotEqual(git('rev-parse', 'main^{tree}'), git('rev-parse', f'{merge_base}^{{tree}}'))
            git('switch', 'develop')
            git('merge', '--no-ff', '-m', 'integrate main hotfix', 'main')
            self.assertEqual(git('merge-base', 'main', 'develop'), git('rev-parse', 'main'))
