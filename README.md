# Zadarma CLI

A Go command-line interface for the Zadarma VoIP API.

## Features

- Account balance lookup
- SIP listing and status lookup
- Phone/DID management commands:
  - List owned numbers
  - List available countries
  - List country destinations
  - Inspect a specific virtual number
- SMS commands:
  - Send SMS
  - List valid senders
  - Get webhook URL
  - Set webhook URL and enable SMS hooks
  - Run a local listener for incoming SMS events
- PBX info lookup (with optional filters)
- Call statistics lookup (with optional filters)
- Registered inbound SIP voice service with a scripted greeting and audio echo
- Text (default) and JSON output (`--output text|json`)
- Shell completion support (`completion` command)
- Debug logging (`--debug`)

## Installation

Build from source:

```bash
go build -o zadarma-cli ./cmd/zadarma
```

## Authentication

Use environment variables (recommended):

```bash
export ZADARMA_API_KEY="your_api_key"
export ZADARMA_API_SECRET="your_api_secret"
# SIP registration credentials are separate from REST account credentials.
export ZADARMA_SIP_USER="your_sip_login"
export ZADARMA_SIP_PASSWORD="your_sip_password"
```

Or pass per command:

```bash
zadarma-cli --key "KEY" --secret "SECRET" balance
```

## Usage

```bash
zadarma-cli [command] [flags]
```

### Global Flags

| Flag | Description |
|------|-------------|
| `-h, --help` | Show help |
| `-v, --version` | Show CLI version |
| `-k, --key` | Zadarma API key |
| `-s, --secret` | Zadarma API secret |
| `--sip-user` | SIP login for voice registration (`ZADARMA_SIP_USER`) |
| `--sip-password` | SIP password for voice registration (`ZADARMA_SIP_PASSWORD`) |
| `-o, --output` | Output format: `text` (default) or `json` |
| `-d, --debug` | Enable debug output |
| `--dry-run` | Validate locally and print a JSON request preview without network access |

Mutation commands (`sms send`, webhook URL/hook changes, `sms set-webhook`,
`sms listen --webhook`, `sip caller-id`, `phone route set`, and SIP forwarding
changes support `--dry-run`; inspect the preview before running a live write.
Webhook configuration is account-wide and
replaces the shared callback destination. Offline previews cannot know the
current remote URL or hook state. Read commands (`balance`, `sip list/info`,
phone lookups, SMS template/sender lookup, webhook inspection, inbox reads,
`pbx info`, and `statistics`) are idempotent. Writes are not automatically
retried.

### Registered inbound voice service

`voice serve` registers a configured SIP extension, answers one call at a time,
plays a local mono PCM16 16 kHz WAV greeting (maximum 60 seconds), collects up
to five seconds of caller audio, and echoes the utterance. It does not use
speech recognition or change a Zadarma DID route. A simultaneous call receives
SIP 486 Busy. Prepare a dedicated extension, registrar host, permitted caller
ID, and local test file before starting:

```bash
zadarma-cli --output json --dry-run voice serve \
  --registrar sip.example.net:5060 --listen 0.0.0.0:5060 \
  --advertise-ip 203.0.113.10 --media-bind-ip 0.0.0.0 \
  --greeting-wav ./greeting.wav
zadarma-cli --output json voice serve \
  --registrar sip.example.net:5060 --listen 0.0.0.0:5060 \
  --advertise-ip 203.0.113.10 --media-bind-ip 0.0.0.0 \
  --greeting-wav ./greeting.wav
```

The preview is offline and does not open the WAV file. Live operation needs
`ZADARMA_SIP_USER` and `ZADARMA_SIP_PASSWORD` (or the corresponding flags), a
reachable registrar, and the correct public advertised IPv4 address. Permit
SIP UDP on the configured listen port (default 5060) and bidirectional RTP UDP
on the host's ephemeral UDP port range. NAT must forward both to the service;
the public address is advertised in SIP and SDP. The selected Zadarma
extension must deliver inbound calls to this registered contact. If
registration or the service is unavailable, provider-side DID routing/fallback
applies; this command does not modify it. Stop with SIGINT or SIGTERM to
attempt unregister. Obtain explicit approval before starting live registration.

Voice registration and DID routing are separate from SMS callback
configuration. `voice serve` neither reads nor changes the shared SMS, number
lookup, call tracking, or speech recognition webhook URL or hook flags; keep
those enabled hooks on their existing consumers. Before an approved inbound
call trial, inspect and save the existing DID route with `phone route show`,
then preview the temporary `phone route set` and its restore using the recorded
previous SIP ID. Restore with a separately approved route set and read the
route back after the trial; do not leave a test route active unless intended.

### Outbound scripted call

`voice dial` places one SIP call to the explicitly selected destination, plays
the local WAV greeting, and echoes one bounded utterance. It emits JSON state
events followed by exactly one terminal event; `--deadline` bounds ringing and
the scripted session, and the command never redials an uncertain call. The
offline preview normalizes the destination and marks the call as billable
intent without loading audio or opening sockets:

```bash
zadarma-cli --output json --dry-run voice dial \
  --to "+1 (415) 555-0123" --server sip.example.net:5060 \
  --advertise-ip 203.0.113.10 --media-bind-ip 0.0.0.0 \
  --greeting-wav ./greeting.wav --deadline 30s
```

An actual call requires SIP credentials, the provider's outbound proxy/server,
a public advertised IPv4 address and bidirectional SIP/RTP network access.
Before any live call, get operation-specific approval for the exact destination
and possible charges, confirm caller ID permissions and the controlled
answering endpoint, and inspect/save any DID route that might be changed by a
separate operation. `voice dial` itself does not modify provider routes or
shared webhook hooks.

### Conversational voice mode

Both SIP directions accept `--mode conversation --provider synthetic` for a
deterministic local provider path, or `--mode conversation --provider aws`
with explicit `--aws-region`, `--language`, `--bedrock-model`, and
`--polly-voice`. The default remains `--mode scripted`, which keeps the local
WAV greeting and bounded echo behavior. Conversation calls greet inbound and
outbound callers differently, keep state within one call, and allow caller
speech to interrupt generated audio. The assistant only returns speech or a
hangup action; it has no account configuration or dial tools.

AWS mode sends call audio to Transcribe, recognized text to Bedrock, and reply
text to Polly. The CLI does not log or persist audio or transcripts. AWS
credentials and service permissions must be configured for all three services;
review applicable provider data handling and retention settings. AWS mode can
incur service charges in addition to SIP call charges. Its dry-run is offline
and reports the selected mode and region without loading credentials, opening
sockets, or contacting AWS. A live call still needs operation-specific
approval for the destination or extension, provider charges, and network
access.

### Voice operations and deployment

`ops/zadarma-voice.service.example` shows a systemd deployment with a
dedicated unprivileged account, a separate `/etc/zadarma/sip.env` for SIP
credentials, bounded restart backoff, and SIGTERM cleanup. Set the executable,
registrar, stable advertised IPv4, bind addresses, and greeting path for the
host before installing it. Keep REST API credentials and optional AWS
credentials in their own credential source; do not put secrets in unit command
arguments. Systemd restart can retry service failures but does not repair a
bad route or firewall mapping.

The supported NAT layout is one service with a stable public IPv4 or explicit
one-to-one UDP NAT preserving ports. Permit inbound SIP UDP on the configured
listen port and bidirectional RTP UDP for the host's ephemeral media ports;
advertise the externally reachable IPv4 in SIP and SDP, and disable SIP ALG.
The CLI does not implement ICE, STUN, TURN, or symmetric RTP traversal. HTTPS
SMS/event delivery is a separate listener and firewall path; webhook traffic
does not carry SIP signaling or RTP media.

In JSON mode, `voice serve` emits registration `registered`, `retrying`, and
`unregistered` states plus call `ringing`, `answered`, and terminal events.
Each call event has a random local call ID, active call count, duration and
final RTP packet counters. IDs are local correlations only; no mapping to a
provider call ID is asserted. The service stores no audio or transcript by
default. Check `registered` for registrar health and sent/received packet
counters on terminal events for media health; zero or one direction's packets
indicates an incomplete media path. SIGTERM cancels the active session, closes
RTP/SIP sockets, waits for handlers, and attempts bounded unregister. A prior
DID route must be restored separately with the recorded SIP ID after any
approved live trial.

## Command Reference

### `balance`
- `zadarma-cli balance`

### `sip`
- `zadarma-cli sip list`
- `zadarma-cli sip info <ID>`
- `zadarma-cli sip caller-id --id <ID> --number <NUMBER>`
- `zadarma-cli sip forwarding show [ID]`
- `zadarma-cli sip forwarding status --id <ID> --status <on|off>`
- `zadarma-cli sip forwarding destination --id <ID> --number <NUMBER> [--condition <always|unavailable>]`

### `phone`
- `zadarma-cli phone list [number...]`
- `zadarma-cli phone countries`
- `zadarma-cli phone country <code>`
- `zadarma-cli phone number <number>`
- `zadarma-cli phone route show <number>`
- `zadarma-cli phone route set <number> --sip-id <existing-ID> --previous-sip-id <inspected-ID>`

Use `sip list` to select a dedicated test extension and record its register
host in the voice service configuration. Check its permitted caller ID is a
purchased number before a calling test. Inspect the current DID with `phone
route show`; route changes require the inspected prior SIP ID and stop if the
live route has changed. Keep the JSON restore preview and review it before an
approved restore. Forwarding status changes do not alter destination;
destination changes do not toggle status. SIP registration credentials are
separate (`ZADARMA_SIP_USER` and `ZADARMA_SIP_PASSWORD`); diagnostics never
report their values or presence.

### `voice`
- `zadarma-cli voice serve --registrar <host:port> --advertise-ip <IPv4> --greeting-wav <path>`
- `zadarma-cli voice dial --to <number> --server <host:port> --advertise-ip <IPv4> --greeting-wav <path> --deadline <duration>`

### `sms`
- `zadarma-cli sms send --phone <number> --message <text> [--sender <sender>] [--language <language>]`
- `zadarma-cli sms templates [--language <language>] [--skip <0-based-offset>] [--limit <1-1000>]`
- `zadarma-cli sms senders [phones]`
- `zadarma-cli sms senders --phones <comma-separated>`
- `zadarma-cli sms get-webhook`
- `zadarma-cli sms set-webhook <WEBHOOK> [--port <port>]`
- `zadarma-cli sms listen [--webhook <WEBHOOK>] [--port <port>]`
- `zadarma-cli sms inbox list --db <path> [--after-id <id>] [--limit 1-100]`
- `zadarma-cli sms inbox show <local-id> --db <path>`
- `zadarma-cli sms webhook inspect`
- `zadarma-cli sms webhook set-url <HTTPS_URL>`
- `zadarma-cli sms webhook set-hook <event> <enable|disable>`
- `zadarma-cli sms webhook clear`

SMS send results retain the provider fields and add `outcome`,
`accepted_recipients`, and `denied_recipients`; denied reasons are bounded and
HTML-escaped. A transport failure is reported as an uncertain send outcome;
the CLI does not resubmit the request.

### `pbx`
- `zadarma-cli pbx info [--pbx-id <id>] [--numbers <comma-separated>]`

### `statistics`
- `zadarma-cli statistics [--start "YYYY-MM-DD HH:MM:SS"] [--end "YYYY-MM-DD HH:MM:SS"] [--sip <id>]`

### `completion`
- `zadarma-cli completion bash`
- `zadarma-cli completion zsh`
- `zadarma-cli completion fish`
- `zadarma-cli completion powershell`

Load completion for the installed binary in your current shell:

```bash
# Bash
source <(zadarma-cli completion bash)
```

```zsh
# Zsh
autoload -Uz compinit && compinit
source <(zadarma-cli completion zsh)
```

Add these lines to your shell startup file to enable completion in new sessions. Prefer generating from the installed binary over using the snapshots in `completions/`.

### `skill` and `doctor`

- `zadarma-cli skill > SKILL.md` exports the bundled agent instructions, with no credentials or repository checkout required.
- `zadarma-cli doctor --output json` reports whether credentials are configured; it makes no network calls.
- `zadarma-cli doctor --online --output json` also sends a read-only balance request with a five-second deadline. Add `--sandbox` to check the sandbox endpoint, or `--dry-run` to skip the request and preview it.

Doctor reports each check as `passed`, `failed`, or `skipped` on stdout. Failed checks produce a nonzero exit and a diagnostic on stderr; credentials and provider response bodies are never included.

### Non-interactive usage

All commands accept inputs through arguments, flags, or environment variables; none prompt or read stdin. For example, run `zadarma-cli --output json balance </dev/null` in CI. Missing required input fails immediately with a nonzero exit. Run `--dry-run` first for any mutation and review the preview before issuing the live command. Help, `--version`/`-v`, completion, and skill export all work offline without credentials.

## Example: JSON Output

```bash
zadarma-cli --output json phone list
```

### Local SMS webhook walkthrough

Run the local listener, then expose its port with a temporary tunnel such as
Localtunnel (`npx localtunnel --port 8080`). Pass the HTTPS tunnel URL to
`sms set-webhook`; this replaces the account-wide callback URL and enables SMS
notifications. The listener accepts POST callbacks only when their `Signature`
matches the configured API secret, and prints accepted SMS events as NDJSON
with `--output json`. Stop the command and tunnel when finished. Use synthetic
callbacks for local verification; configuring a provider webhook is a live
account mutation.

With `--accept-other-hooks`, `sms listen` is the single consumer of the shared
webhook: it no longer refuses while call_tracking, number_lookup, or
speech_recognition hooks are enabled, and prints each signed non-SMS callback
as `{"event":...,"result":...}` (raw provider JSON, untrusted). SMS handling and
the inbox are unchanged; unsigned callbacks are still rejected.

### Durable SMS inbox and shared webhook operations

Listening remains stdout-only unless you pass `--inbox-db` or set
`ZADARMA_SMS_INBOX_DB`. For example:

```bash
export ZADARMA_SMS_INBOX_DB="$HOME/.local/state/zadarma-cli/inbox.db"
zadarma-cli --output json --dry-run sms listen --webhook https://stable.example.net/zadarma/sms
zadarma-cli --output json sms listen --webhook https://stable.example.net/zadarma/sms --retention-days 90
zadarma-cli --output json sms inbox list --after-id 0 --limit 25
zadarma-cli --output json sms inbox show 1
```

The inbox is an optional local SQLite database. Its directory must be private
(mode `0700`) and the database is set to `0600`; an existing non-private parent
is rejected. Use `--retention-days 0` to keep messages indefinitely. Otherwise
messages older than the configured number of days are removed when the inbox
opens and on each new delivery. List pages use ascending stable local IDs and a
keyset cursor: use the returned `next_after_id` as the next `--after-id` value.
Arrivals are append-only; identical SMS bodies are retained as separate rows
because the provider callback does not supply a stable delivery ID. The SQLite
driver is pure Go (`modernc.org/sqlite`), so builds do not require CGO or a
system SQLite development package; it adds module dependencies and compile
time.

The Zadarma webhook URL is shared by SMS, number lookup, call tracking, and
speech recognition hooks. `sms webhook inspect` shows the current URL and each
hook flag. The foreground SMS listener refuses to replace or use the shared
URL while a non-SMS hook is enabled, because it has no consumer for those event
types and responds with HTTP 501 to unsupported events. Keep enabled events on
their existing consumer or disable only the hooks that have no consumer before
starting the SMS listener. `sms webhook set-url` deliberately redirects every
enabled event to the new URL; its dry-run lists all affected hook types but
cannot know their current flags. Inspect the current settings first.

Before changing a URL, record the old URL and hook flags from `sms webhook
inspect`. Restore the URL with `sms webhook set-url <saved-url>` and restore any
individual hook flags changed during the operation with `sms webhook set-hook
<event> <enable|disable>`. `sms webhook clear` deletes only the shared URL;
hook flags remain enabled and stop delivering until a URL is restored. The
legacy `sms get-webhook`, `sms set-webhook`, and `sms listen --webhook` paths
remain available; `set-webhook` still starts the listener in the foreground.
For a live endpoint, use a stable HTTPS URL and preserve a copy of its prior
configuration before making changes.

Example preflight:

```bash
zadarma-cli --output json --dry-run sms send --phone 14155559999 --message "Hello"
zadarma-cli --output json --dry-run sip caller-id --id 123456 --number 14155551234
```

## For AI Agents

AI agents should use the `SKILL.md` file in this repository for CLI usage guidelines and best practices.

## API Documentation

https://zadarma.com/en/support/api/

## License

MIT
