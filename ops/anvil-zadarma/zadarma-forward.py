#!/usr/bin/python3
"""Read zadarma-cli listener JSON lines on stdin and send each event to the
Hermes Telegram home channel via `hermes send` (no LLM in the loop)."""
import json
import subprocess
import sys


def fmt(o):
    ev = o.get('event', '?')
    if ev == 'SMS':
        return (f"SMS from {o.get('caller_id', '?')} to {o.get('caller_did', '?')}\n"
                f"{o.get('timestamp', '')}\n\n{o.get('text', '')}")
    return f"{ev}\n{json.dumps(o.get('result'), ensure_ascii=False, indent=1)}"


for line in sys.stdin:
    try:
        msg = fmt(json.loads(line))
    except (ValueError, AttributeError):
        continue
    try:
        r = subprocess.run(['podman', 'exec', '-i', 'hermes', 'hermes', 'send', '-q', '--to', 'telegram',
                            '--subject', '[Zadarma]', '--file', '-'],
                           input=msg[:3800], text=True, capture_output=True, timeout=60)
        if r.returncode:
            print(f'telegram send failed rc={r.returncode}: {r.stderr.strip()[-300:]}', file=sys.stderr, flush=True)
    except subprocess.TimeoutExpired:
        print('telegram send timed out', file=sys.stderr, flush=True)
