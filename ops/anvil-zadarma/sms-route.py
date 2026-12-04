#!/usr/bin/env python3
"""Route https://sms.o-st.dev/zadarma to the host SMS listener and remove the
custom firewalld service `zadarma-cli`.

Default mode is a dry run. Apply and rollback require root:
  sudo python3 sms-route.py --apply
  sudo python3 sms-route.py --rollback   # Traefik route only; firewalld is not restored
"""
import argparse
import copy
import difflib
import fcntl
import os
import shutil
import subprocess
import sys
import tempfile
from contextlib import contextmanager
from pathlib import Path

import yaml

CONFIG = Path('/opt/traefik/config/dynamic.yaml')
BACKUP = CONFIG.with_name('dynamic.yaml.before-zadarma-sms')
STATIC = CONFIG.with_name('traefik.yaml')
BACKEND = 'http://127.0.0.1:18881'
NAME = 'zadarma-sms'
HOST = 'sms.o-st.dev'
PATH = '/zadarma'
RATELIMIT = 'default-ratelimit'
FW_SERVICE = 'zadarma-cli'

# No login middleware: Zadarma must reach the endpoint directly. The listener
# authenticates callbacks by their Signature header; GET is only for zd_echo.
ROUTE = {
    'routers': {NAME: {
        'rule': f"Host(`{HOST}`) && Path(`{PATH}`) && (Method(`GET`) || Method(`POST`))",
        'entryPoints': ['websecure'],
        'middlewares': [RATELIMIT + '@file'],
        'service': NAME,
        'tls': {'certResolver': 'letsencrypt'},
    }},
    'services': {NAME: {'loadBalancer': {'servers': [{'url': BACKEND}]}}},
}


def candidate(original):
    doc = yaml.safe_load(original)
    http = doc['http']
    if RATELIMIT not in http.get('middlewares', {}):
        raise ValueError(f'middleware {RATELIMIT} is missing')
    present = [http[key].get(NAME) for key in ROUTE]
    if any(NAME in http[key] for key in ROUTE):
        if present == [value[NAME] for value in ROUTE.values()]:
            return original
        raise ValueError(f'{NAME} already exists with different settings')
    if any(HOST in str(r.get('rule', '')) for r in http['routers'].values()):
        raise ValueError(f'an existing router references {HOST}')
    lines = original.splitlines(keepends=True)
    expected = copy.deepcopy(doc)
    for key, addition in ROUTE.items():
        header = f'  {key}:\n'
        if lines.count(header) != 1:
            raise ValueError(f'expected exactly one block header: {key}')
        index = lines.index(header) + 1
        lines.insert(index, ''.join('    ' + line + '\n' for line in yaml.safe_dump(addition, width=200).splitlines()))
        expected['http'][key].update(addition)
    result = ''.join(lines)
    if yaml.safe_load(result) != expected:
        raise ValueError('candidate changes more than the SMS route')
    return result


def replace(content):
    fd, name = tempfile.mkstemp(prefix='.zadarma-', dir=CONFIG.parent)
    try:
        with os.fdopen(fd, 'w') as stream:
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        shutil.copystat(CONFIG, name)
        os.replace(name, CONFIG)
    finally:
        Path(name).unlink(missing_ok=True)


@contextmanager
def directory_lock():
    fd = os.open(CONFIG.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        yield
    finally:
        os.close(fd)


def fw(*args, check=False):
    return subprocess.run(['firewall-cmd', *args], capture_output=True, text=True, check=check)


def firewall_plan():
    """Return [(zone, permanent?)] where the service is enabled, plus whether its definition exists."""
    permanent = fw('--permanent', '--info-service', FW_SERVICE).returncode == 0
    runtime = fw('--info-service', FW_SERVICE).returncode == 0
    if not (permanent or runtime):
        return [], False, False
    zones = subprocess.run(['firewall-cmd', '--get-zones'], capture_output=True, text=True, check=True).stdout.split()
    plan = []
    for zone in zones:
        if fw('--zone', zone, '--query-service', FW_SERVICE).returncode == 0:
            plan.append((zone, False))
        if fw('--permanent', '--zone', zone, '--query-service', FW_SERVICE).returncode == 0:
            plan.append((zone, True))
    return plan, True, permanent


def firewall_cleanup(apply):
    if os.geteuid() != 0:
        print(f'firewalld: run as root to inspect service {FW_SERVICE}.')
        return
    plan, exists, permanent_def = firewall_plan()
    if not exists:
        print(f'firewalld: service {FW_SERVICE} not defined; nothing to remove.')
        return
    for zone, permanent in plan:
        print(f"firewalld: {'would remove' if not apply else 'removing'} {FW_SERVICE} from zone {zone} ({'permanent' if permanent else 'runtime'})")
    if permanent_def:
        print(f"firewalld: {'would delete' if not apply else 'deleting'} permanent service definition {FW_SERVICE}")
    else:
        print(f'firewalld: {FW_SERVICE} exists only at runtime; reload will drop it')
    if not apply:
        return
    for zone, permanent in plan:
        fw(*(['--permanent'] if permanent else []), '--zone', zone, '--remove-service', FW_SERVICE, check=True)
    if permanent_def:
        fw('--permanent', '--delete-service', FW_SERVICE, check=True)
    fw('--reload', check=True)
    stale = Path(f'/etc/firewalld/services/{FW_SERVICE}.xml.old')
    if stale.exists():
        stale.unlink()
        print(f'firewalld: removed {stale}')
    print('firewalld: reloaded.')


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--dry-run', action='store_true', help='show planned changes (default)')
    mode.add_argument('--apply', action='store_true', help='back up and add the route, remove the firewalld service')
    mode.add_argument('--rollback', action='store_true', help='restore the Traefik backup if nothing else changed')
    args = parser.parse_args()
    if (args.apply or args.rollback) and os.geteuid() != 0:
        parser.error('apply and rollback require root')
    static = yaml.safe_load(STATIC.read_text())
    file = static['providers']['file']
    if file.get('filename') != '/etc/traefik/dynamic.yaml' or not file.get('watch'):
        raise ValueError('unexpected Traefik file provider configuration')
    with directory_lock():
        original = CONFIG.read_text()
        if args.rollback:
            before = BACKUP.read_text()
            if original == before:
                print('Original config already active.')
                return
            if original != candidate(before):
                raise ValueError('live config changed since apply; refusing to overwrite it')
            replace(before)
            print(f'Restored {CONFIG}; backup retained.')
            return
        updated = candidate(original)
        if updated == original:
            print('Traefik: SMS route already configured.')
        elif not args.apply:
            sys.stdout.writelines(difflib.unified_diff(original.splitlines(True), updated.splitlines(True), str(CONFIG), 'candidate', n=0))
        else:
            if BACKUP.exists():
                if BACKUP.read_text() != original:
                    raise ValueError('existing backup does not match live config; refusing to overwrite it')
            else:
                fd = os.open(BACKUP, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                with os.fdopen(fd, 'w') as stream:
                    stream.write(original)
                    stream.flush()
                    os.fsync(stream.fileno())
            if CONFIG.read_text() != original:
                raise ValueError('live config changed during apply')
            replace(updated)
            print(f'Traefik: installed {HOST}{PATH} -> {BACKEND}; backup: {BACKUP}')
    firewall_cleanup(args.apply)


if __name__ == '__main__':
    try:
        main()
    except (ValueError, OSError, KeyError, TypeError, yaml.YAMLError, subprocess.CalledProcessError) as exc:
        sys.exit(f'Aborted: {exc}')
