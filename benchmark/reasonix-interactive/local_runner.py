"""Run frozen Reasonix in a dedicated local test UID; operator-only mailbox."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import threading
import time
from bridge import Mailbox, MODEL, atomic_json, validate_reply, validate_request

UID = GID = 65534


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def snapshot(directory):
    return {str(p.relative_to(directory)): digest(p) for p in sorted(directory.rglob('*')) if p.is_file() and not p.is_symlink()}


def as_agent():
    return ['setpriv', '--reuid=65534', '--regid=65534', '--clear-groups', '--no-new-privs']


def run(a):
    if os.geteuid() != 0:
        raise RuntimeError('requires root operator and separate unprivileged test UID')
    root, fixture, binary, bwrap = (p.resolve() for p in (a.root, a.fixture, a.binary, a.bwrap))
    manifest = json.loads(a.manifest.read_text())
    root.mkdir(mode=0o711, parents=False, exist_ok=False)
    root.chmod(0o711)
    work = root / 'workspace'
    home = root / 'home'
    work.mkdir(mode=0o700)
    home.mkdir(mode=0o700)
    for directory in (work, home):
        os.chown(directory, UID, GID)
    for p in fixture.iterdir():
        if not p.is_file() or p.is_symlink():
            raise ValueError('fixture must be flat regular files')
        shutil.copyfile(p, work / p.name)
        os.chown(work / p.name, UID, GID)
        (work / p.name).chmod(0o600)
    atomic_json(root / 'manifest.json', manifest)
    (root / 'manifest.json').chmod(0o600)
    atomic_json(root / 'before.json', snapshot(work))
    env = {'PATH': str(bwrap.parent) + ':/usr/local/bin:/usr/bin:/bin', 'LANG': 'C.UTF-8', 'HOME': str(home), 'REASONIX_HOME': str(home), 'REASONIX_RELEASE_CACHE_GUARD': '1', 'NO_PROXY': '127.0.0.1,localhost', 'PYTHONDONTWRITEBYTECODE': '1'}
    probe = [str(bwrap), '--ro-bind', '/', '/', '--dev', '/dev', '--proc', '/proc', '--', 'true']
    subprocess.run(as_agent() + probe, env=env, check=True, timeout=10)
    subprocess.run(as_agent() + probe[:1] + ['--unshare-net'] + probe[1:], env=env, check=True, timeout=10)
    outside = root / 'outside-probe.txt'
    outside.write_text('unchanged')
    os.chown(outside, UID, GID)
    # Even an otherwise writable file must not be writable through bwrap.
    deny = subprocess.run(as_agent() + [str(bwrap), '--unshare-net', '--ro-bind', '/', '/', '--dev', '/dev', '--proc', '/proc', '--bind', str(work), str(work), '--', '/bin/sh', '-c', 'printf changed > "$1"', 'probe', str(outside)], env=env, capture_output=True, timeout=10)
    if deny.returncode == 0 or outside.read_text() != 'unchanged':
        raise RuntimeError('sandbox outside-write probe failed')
    server = Mailbox(root / 'mailbox', timeout=180, max_rounds=24)
    server.directory.chmod(0o700)
    if subprocess.run(as_agent() + ['test', '-r', str(server.directory / 'connection.json')], env=env).returncode == 0:
        raise RuntimeError('agent can read mailbox')
    atomic_json(root / 'sandbox.json', {'base_probe': True, 'network_namespace_probe': True, 'outside_write_denied': True, 'mailbox_read_denied': True, 'uid': UID, 'bwrap_sha256': digest(bwrap)})
    threading.Thread(target=server.serve_forever, daemon=True).start()
    config = f'''default_model = "bridge/{MODEL}"

[[providers]]
name = "bridge"
kind = "responses"
base_url = "http://127.0.0.1:{server.server_port}/v1"
model = "{MODEL}"
api_key_env = "BENCHMARK_BRIDGE_KEY"
responses_mode = "stateless"
supported_efforts = ["high"]
context_window = 65536
max_output_tokens = 8192
idle_timeout_seconds = 120
web_search = false
'''
    for name, content in [('.env', 'BENCHMARK_BRIDGE_KEY=' + server.key + '\n'), ('config.toml', config)]:
        p = home / name
        p.write_text(content)
        os.chown(p, UID, GID)
        p.chmod(0o600)
    start = time.monotonic()
    args = as_agent() + [str(binary), 'run', '--permission-mode', 'auto', '--model', 'bridge/' + MODEL, '--effort', 'high', '--max-steps', '12', '--output-format', 'text', manifest['prompt']]
    p = None
    try:
        with (root / 'stdout.log').open('wb') as out, (root / 'stderr.log').open('wb') as err:
            p = subprocess.Popen(args, cwd=work, env=env, stdout=out, stderr=err)
            try:
                code = p.wait(timeout=900)
            except subprocess.TimeoutExpired:
                p.kill()
                code = p.wait()
        atomic_json(root / 'run.json', {'exit_code': code, 'rounds': server.round, 'wall_seconds': round(time.monotonic()-start, 3), 'binary_sha256': digest(binary), 'kind': 'synthetic_current_session_coding_smoke', 'official_benchmark': False})
        atomic_json(root / 'after.json', snapshot(work))
        frozen = root / 'frozen'
        shutil.copytree(work, frozen, symlinks=True)
        frozen.chmod(0o700)
    finally:
        if p is not None and p.poll() is None:
            p.kill(); p.wait()
        server.shutdown(); server.server_close()


def reply(a):
    root = a.root.resolve()
    manifest = json.loads((root / 'manifest.json').read_text())
    stem = root / 'mailbox' / f'{a.round:03d}'
    q = json.loads(stem.with_suffix('.request.json').read_text())
    r = json.load(sys.stdin)
    r['request_sha256'] = q['request_sha256']
    _, calls = validate_reply(r, q['request_sha256'], validate_request(q['request']))
    for c in calls:
        name, args = c['name'], c['arguments']
        if name == 'read_file' and args.get('path') in manifest['read_paths'] and set(args) <= {'path', 'offset', 'limit'}:
            continue
        if name == 'write_file' and args.get('path') in manifest['write_paths'] and set(args) == {'path', 'content'} and isinstance(args['content'], str):
            continue
        if name == 'edit_file' and args.get('path') in manifest['write_paths'] and set(args) == {'path', 'old_string', 'new_string'} and all(isinstance(args[k], str) for k in args):
            continue
        if name == 'bash' and args.get('command') in manifest['commands'] and set(args) <= {'command', 'description', 'timeout_seconds', 'verifies'}:
            continue
        raise ValueError('call outside task allowlist: ' + name)
    target = stem.with_suffix('.response.json')
    if target.exists():
        raise FileExistsError('first response is immutable')
    atomic_json(target, r)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    subs = parser.add_subparsers(dest='action', required=True)
    p = subs.add_parser('run')
    for flag in ('root','fixture','binary','bwrap','manifest'):
        p.add_argument('--'+flag, type=Path, required=True)
    p = subs.add_parser('reply')
    p.add_argument('--root', type=Path, required=True)
    p.add_argument('--round', type=int, required=True)
    a = parser.parse_args()
    (run if a.action == 'run' else reply)(a)
