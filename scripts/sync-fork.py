#!/usr/bin/env python3
"""Merge a stable release. Preserve fork CI and normalize update URLs before diff3."""
import re
import subprocess as sp
import sys
import tempfile
from pathlib import Path

UPSTREAM = 'ldjx7/multi-agent-account-manager'
FORK = 'hejun041/multi-agent-account-manager'
UPDATER = 'src-tauri/src/updater.rs'


def git(*args, **kwargs):
    return sp.run(['git', *args], check=True, **kwargs)


def read(*args):
    return git(*args, stdout=sp.PIPE).stdout.decode()


def normalize(text):
    # Only binary update endpoints, not discussions, QR codes or acknowledgements.
    return text.replace(UPSTREAM + '/releases', FORK + '/releases')


def resolve_updater():
    with tempfile.TemporaryDirectory() as temp:
        files = []
        for stage in (2, 1, 3):
            path = Path(temp, str(stage))
            path.write_text(normalize(read('show', f':{stage}:{UPDATER}')))
            files.append(path)
        result = read('merge-file', '-p', *files)
    Path(UPDATER).write_text(result)
    git('add', UPDATER)


def merge(tag):
    if not re.fullmatch(r'v\d+\.\d+\.\d+', tag):
        raise ValueError('Expected a stable release tag')
    if read('status', '--porcelain'):
        raise RuntimeError('Use a clean checkout')
    git('fetch', '--no-tags', f'https://github.com/{UPSTREAM}.git', 'refs/tags/' + tag)
    tip = read('rev-parse', 'FETCH_HEAD^{commit}').strip()
    if sp.run(['git', 'merge-base', '--is-ancestor', tip, 'HEAD']).returncode == 0:
        return
    sp.run(['git', 'merge', '--no-commit', '--no-ff', tip])
    if read('rev-parse', 'MERGE_HEAD').strip() != tip:
        raise RuntimeError('Unexpected merge head')
    # Never import workflows into a job that owns the fork signing credentials.
    git('restore', '--source=HEAD', '--staged', '--worktree', '--', '.github/workflows')
    if UPDATER in read('diff', '--name-only', '--diff-filter=U').splitlines():
        resolve_updater()
    conflicts = read('diff', '--name-only', '--diff-filter=U').splitlines()
    if conflicts:
        raise RuntimeError('Unresolved upstream conflicts: ' + ', '.join(conflicts))
    p = Path(UPDATER)
    p.write_text(normalize(p.read_text()))
    git('add', UPDATER)
    git('commit', '-m', f'Merge upstream stable {tag}')


if __name__ == '__main__':
    merge(sys.argv[1])
