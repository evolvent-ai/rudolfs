#!/usr/bin/env python3
"""Exercise independent local Git storage with an external Git LFS service."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--lfs-url', required=True)
    parser.add_argument('--work-dir', required=True, type=Path)
    args = parser.parse_args()
    base = args.work_dir.resolve()
    base.mkdir(parents=True, exist_ok=False)
    env = os.environ.copy()
    env['GIT_TERMINAL_PROMPT'] = '0'

    def git(cwd, *command):
        result = subprocess.run(
            ['git', '-c', 'credential.helper=',
             '-c', 'filter.lfs.process=git-lfs filter-process',
             '-c', 'filter.lfs.required=true',
             '-c', 'lfs.activitytimeout=600',
             '-c', 'lfs.concurrenttransfers=1',
             '-c', 'lfs.transfer.maxretries=1', *command],
            cwd=cwd, env=env, capture_output=True, text=True, timeout=900,
        )
        if env.get('GIT_TRACE') == '1':
            with (base / 'git-trace.log').open('a') as trace:
                trace.write(result.stderr)
        if result.returncode:
            raise RuntimeError(result.stderr + result.stdout)
        return result.stdout.strip()

    def hashes(folder):
        return {name: hashlib.sha256((folder / name).read_bytes()).hexdigest()
                for name in ['data.bin', 'model.bin']}

    started = time.monotonic()
    branch = 'codex/lfs-smoke-test'
    origin, writer, reader = (base / name for name in ['origin.git', 'writer', 'reader'])
    git(base, 'init', '--bare', '--initial-branch=' + branch, str(origin))
    git(base, 'clone', str(origin), str(writer))
    git(writer, 'config', 'user.name', 'Rudolfs Smoke Test')
    git(writer, 'config', 'user.email', 'rudolfs-smoke@example.invalid')
    git(writer, 'lfs', 'install', '--local')
    git(writer, 'config', 'lfs.locksverify', 'false')
    git(writer, 'config', '-f', '.lfsconfig', 'lfs.url', args.lfs_url)
    git(writer, 'lfs', 'track', '*.bin')
    (writer / 'data.bin').write_bytes(os.urandom(1024 * 1024))
    (writer / 'model.bin').write_bytes(os.urandom(8 * 1024 * 1024))
    (writer / 'README.md').write_text('Synthetic Git LFS test data only.\n')
    first = hashes(writer)
    git(writer, 'add', '.')
    git(writer, 'commit', '-m', 'Add synthetic data and model')
    first_commit = git(writer, 'rev-parse', 'HEAD')
    phase_started = time.monotonic()
    git(writer, 'push', '-u', 'origin', branch)
    initial_push_seconds = round(time.monotonic() - phase_started, 3)
    print('PASS initial Git push and 1 MiB + 8 MiB LFS upload', flush=True)
    (writer / 'data.bin').write_bytes(os.urandom(1024 * 1024))
    latest = hashes(writer)
    git(writer, 'add', 'data.bin')
    git(writer, 'commit', '-m', 'Update synthetic data')
    git(writer, 'push')
    print('PASS second data version uploaded', flush=True)
    phase_started = time.monotonic()
    git(base, 'clone', str(origin), str(reader))
    clone_seconds = round(time.monotonic() - phase_started, 3)
    assert hashes(reader) == latest
    print('PASS fresh-clone LFS download and SHA-256', flush=True)
    git(reader, 'lfs', 'install', '--local')
    git(reader, 'checkout', '--detach', first_commit)
    assert hashes(reader) == first
    git(reader, 'checkout', branch)
    assert hashes(reader) == latest
    print('PASS historical checkout and return to latest version', flush=True)
    for name in latest:
        pointer = git(origin, 'show', 'HEAD:' + name)
        assert pointer.startswith('version https://git-lfs.github.com/spec/v1')
        assert len(pointer.encode()) < 200
    assert not git(writer, 'status', '--porcelain')
    assert not git(reader, 'status', '--porcelain')
    report = {'passed': True, 'lfs_url': args.lfs_url, 'work_dir': str(base),
              'github_remote_used': False, 'first_version': first,
              'latest_version': latest, 'initial_push_seconds': initial_push_seconds,
              'fresh_clone_seconds': clone_seconds, 'seconds': round(time.monotonic() - started, 2)}
    (base / 'results.json').write_text(json.dumps(report, indent=2))
    print('PASS Git pointers and clean worktrees; report:', base / 'results.json', flush=True)


if __name__ == '__main__':
    main()
