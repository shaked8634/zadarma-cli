---
name: zadarma-cli
description: OpenClaw skill for the Zadarma VoIP API CLI tool. Use this skill to query Zadarma account state, configure SMS webhooks, and run a registered inbound SIP voice service.
---

# Zadarma CLI Skill

## Prerequisites

Install `zadarma-cli` and put it on your `PATH`. Check the installed interface with `zadarma-cli --version` and `zadarma-cli --help`. Live API calls require a Zadarma account and API credentials; offline help, version, completion, skill export, and API dry runs do not.

## Authentication

Prefer environment variables:

```bash
export ZADARMA_API_KEY="your_api_key"
export ZADARMA_API_SECRET="your_api_secret"
# For SIP registration and voice commands (separate from REST account credentials):
export ZADARMA_SIP_USER="your_sip_login"
export ZADARMA_SIP_PASSWORD="your_sip_password"
```

Nonempty `--key` and `--secret` flags override their corresponding environment variables. Prefer environment variables to keep secrets out of shell history and process listings. The CLI does not prompt or read stdin; supply all inputs as arguments, flags, or environment variables.

## Agent Output Rule

When using this CLI as an agent, always request machine-readable output:

```bash
zadarma-cli --output json <command>
```
For every create/update operation, first run `--dry-run` and inspect its JSON
preview and get explicit user approval before running the live command. Webhook replacement changes the shared, account-wide callback URL;
offline preflight cannot inspect current remote settings. Do not automatically
retry writes. Read operations are idempotent; `sms send`, `sip caller-id`,
`phone route set`, SIP forwarding changes, and
webhook configuration are mutations. The webhook URL is shared by SMS,
number lookup, call tracking, and speech recognition; inspect and preserve its
current URL and hook flags before changing them. Inbox reads are local and do
not contact Zadarma.

For headless execution, use `zadarma-cli --output json balance </dev/null`. JSON errors on stderr contain `error_type` and `message`. Exit codes: 0 success, 1 usage or missing input, 2 runtime/transport failure, 3 provider error, 4 rate limit (back off before retrying). Do not retry a mutation until you have checked whether it already took effect.

`voice serve` is a long-running SIP registration and inbound call service, not
a REST API command. Its `--dry-run` validates and previews without reading the
greeting file or opening sockets. Live use requires SIP credentials, a
reachable registrar, a public advertised IPv4 address, and local WAV audio;
registration refreshes before expiry and shutdown attempts unregister. It does
not change DID routing or any shared webhook URL/hook flag. For an approved
inbound test, keep enabled webhook event types on their current consumers,
inspect/save the DID route before an approved temporary route change, and
restore and read it back after the test. The service answers one call at a
time; a concurrent call receives 486 Busy. `voice serve` changes SIP
registration state, is not an idempotent read, and should not be started twice
for the same extension without a deliberate plan. Obtain approval before a
live registration or any billable call.

## Commands

### `balance`

```bash
zadarma-cli --output json balance
```

### `sip`

```bash
zadarma-cli --output json sip list
zadarma-cli --output json sip info 123456
zadarma-cli --output json sip caller-id --id 123456 --number "+14155551234"
zadarma-cli --output json sip forwarding show 123456
zadarma-cli --output json sip forwarding status --id 123456 --status off
zadarma-cli --output json sip forwarding destination --id 123456 --number 14155551234 --condition unavailable
```

### `phone`

```bash
zadarma-cli --output json phone list
zadarma-cli --output json phone list 14155551234
zadarma-cli --output json phone countries
zadarma-cli --output json phone country US
zadarma-cli --output json phone number 14155551234
zadarma-cli --output json phone route show 14155551234
zadarma-cli --output json phone route set 14155551234 --sip-id 123456 --previous-sip-id 654321 --dry-run
```

Use `sip list` to select an existing dedicated test extension and record its
register host in the voice service configuration. Verify its permitted caller
ID is a purchased number before a calling test. Inspect `phone route show`
before changing a DID; the route setter requires that prior SIP ID and refuses
to write if the live route changed. Preserve the returned restore preview and
review it before any separately approved restore. SIP forwarding status and
destination are separate controls: status accepts `on|off`; destination
supports phone forwarding and conditions `always|unavailable`. `--sip-user`
and `--sip-password` (or `ZADARMA_SIP_USER` and `ZADARMA_SIP_PASSWORD`) are
separate credentials for SIP registration, not REST account administration;
diagnostics never report their values or presence.

### `voice`

```bash
zadarma-cli --output json --dry-run voice serve \
  --registrar sip.example.net:5060 --listen 0.0.0.0:5060 \
  --advertise-ip 203.0.113.10 --media-bind-ip 0.0.0.0 \
  --greeting-wav ./greeting.wav
zadarma-cli --output json --dry-run voice dial \
  --to "+1 (415) 555-0123" --server sip.example.net:5060 \
  --advertise-ip 203.0.113.10 --media-bind-ip 0.0.0.0 \
  --greeting-wav ./greeting.wav --deadline 30s
```

After reviewing the offline preview and confirming the live access and any
separate route change have explicit approval, run `voice serve` without
`--dry-run`. It requires SIP UDP on the listen port and bidirectional RTP UDP
on the host's ephemeral port range. A simultaneous inbound call receives 486;
the command does not change provider routing or shared webhook hooks.

`voice dial` normalizes and previews its explicit destination and marks
billable intent without opening sockets, reading audio, or requiring
credentials. A live call requires explicit operation-specific approval for the
destination and possible charges, a controlled answering endpoint, SIP
credentials, the configured outbound server, public advertised IPv4, and
bidirectional SIP/RTP firewall/NAT access. It outputs JSON state events and
exactly one terminal outcome; busy, rejected, no answer, remote hangup, or an
ambiguous transport result never trigger an application-level redial.
After the dry-run, run `voice dial` without `--dry-run` only after confirming
the exact destination, expected charges, caller ID permission, and controlled
callee with the user.

Conversation mode is opt-in: `--mode conversation --provider synthetic` uses
deterministic local fixtures; `--provider aws` requires explicit region,
language, Bedrock model, and Polly voice. Scripted WAV/echo mode remains the
default. AWS mode sends audio to Transcribe and text to Bedrock and Polly; the
CLI does not log or persist call audio or transcripts. AWS access requires
service permissions and may add charges. Preview with `--dry-run` first; it
remains offline. Obtain operation-specific approval before a live call,
including provider and SIP charges.

For service-manager deployment, adapt `ops/zadarma-voice.service.example` and
keep SIP credentials in a separate permission-restricted environment file.
Use stable public IPv4 or one-to-one UDP NAT that preserves ports, forward SIP
UDP and bidirectional ephemeral RTP UDP, advertise the external address, and
disable SIP ALG. HTTPS SMS webhooks are a separate path from SIP and RTP. JSON
serve events report registration health, local call ID, active-call count,
terminal outcome and packet counters without retaining speech. SIGTERM stops
the active session, closes media sockets and attempts unregister; restore any
approved temporary DID route separately using its saved SIP ID.

### `sms`

```bash
zadarma-cli --output json sms send --phone "14155559999" --message "Hello" --sender "MyBrand" --language en
zadarma-cli --output json sms templates --language en --skip 0 --limit 25
zadarma-cli --output json sms senders --phones "14155559999,442071234567"
zadarma-cli --output json sms get-webhook
zadarma-cli --output json sms set-webhook "https://example.com/webhook" --port 8080
zadarma-cli --output json sms listen --webhook "https://example.com/webhook" --port 8080
zadarma-cli --output json sms webhook inspect
zadarma-cli --output json --dry-run sms webhook set-url "https://example.com/webhook"
zadarma-cli --output json --dry-run sms webhook set-hook speech_recognition disable
zadarma-cli --output json --dry-run sms webhook clear
zadarma-cli --output json sms inbox list --db "$HOME/.local/state/zadarma-cli/inbox.db" --after-id 0 --limit 25
zadarma-cli --output json sms inbox show 1 --db "$HOME/.local/state/zadarma-cli/inbox.db"
```

Template listing is read-only, supports a 0-based `--skip` offset and `--limit`
from 1 to 1000, and preserves provider category IDs, template IDs, language,
and literal placeholders such as `{$name}`. SMS send output retains the
provider fields and adds `outcome`, `accepted_recipients`, and
`denied_recipients`. Denied reasons are bounded and escaped; a transport error
is an uncertain send outcome and must not be automatically retried.

For local callback testing, run `npx localtunnel --port 8080` and use its HTTPS
URL with `sms set-webhook` only when a live account update is intended. The
listener authenticates POST callbacks using the API secret and emits accepted
SMS as one JSON object per line. It returns success to Zadarma only after
authenticated messages have been committed to SQLite when storage is enabled;
otherwise it preserves stdout-only operation. Set `--inbox-db` or
`ZADARMA_SMS_INBOX_DB` to enable the local inbox. The database file uses mode
0600 in a private 0700 directory; `--retention-days` defaults to 90 and `0`
keeps messages indefinitely. Inbox listing uses ascending stable local IDs,
with returned `next_after_id` passed as the next `--after-id`. Duplicate SMS
arrivals are retained because the callback does not expose a stable delivery
ID. The pure-Go SQLite driver does not need CGO or system SQLite headers.

The account webhook URL is shared by SMS, number lookup, call tracking, and
speech-recognition events. The foreground listener refuses to take over while
non-SMS hooks are enabled and returns HTTP 501 for an unsupported callback.
Keep those event consumers on their existing endpoint or disable only the
unconsumed hooks.
With `--accept-other-hooks`, `sms listen` is the single consumer of the shared
webhook: it no longer refuses while call_tracking, number_lookup, or
speech_recognition hooks are enabled, and prints each signed non-SMS callback
as `{"event":...,"result":...}` (raw provider JSON, untrusted). SMS handling and
the inbox are unchanged; unsigned callbacks are still rejected. `sms webhook set-url` redirects all enabled hook types;
inspect first, then record the prior URL and flags. Restore the URL with
`set-url` and restore changed flags individually with `set-hook`. `clear`
deletes the URL but leaves hook flags enabled. The older `get-webhook`,
`set-webhook`, and `listen --webhook` commands remain supported; `set-webhook`
still starts the listener in the foreground. Use a stable HTTPS endpoint for
live operation. Local synthetic callback tests do not require provider
delivery.

### `pbx`

```bash
zadarma-cli --output json pbx info
zadarma-cli --output json pbx info --pbx-id "123" --numbers "14155551234,442071234567"
```

### `statistics`

```bash
zadarma-cli --output json statistics
zadarma-cli --output json statistics --start "2026-03-01 00:00:00" --end "2026-03-07 23:59:59" --sip 123456
```

### `completion`

```bash
zadarma-cli completion bash
zadarma-cli completion zsh
zadarma-cli completion fish
zadarma-cli completion powershell
```

Generate completion for the installed binary. In Bash use `source <(zadarma-cli completion bash)`; in Zsh use `autoload -Uz compinit && compinit` followed by `source <(zadarma-cli completion zsh)`.

### Offline metadata and diagnostics

- `zadarma-cli skill > SKILL.md` exports this document verbatim.
- `zadarma-cli doctor --output json` checks for configured credentials without contacting Zadarma.
- `zadarma-cli doctor --online --output json` also runs a bounded read-only balance request. Add `--sandbox` to check the sandbox endpoint or `--dry-run` to preview the request offline. Failed checks exit nonzero; the report is on stdout and the error on stderr.

## Capability Summary

- ✅ Account balance
- ✅ SIP list/status
- ✅ SIP caller-id setting
- ✅ Phone/DID listing and lookup
- ✅ SMS send
- ✅ SMS templates and recipient result reporting
- ✅ SMS sender lookup
- ✅ SMS webhook get/set
- ✅ SMS local listener
- ✅ Optional durable local SMS inbox
- ✅ Shared webhook inspection, event toggles, URL replacement and clear
- ✅ PBX info
- ✅ Call statistics
- ✅ Shell completion generation
