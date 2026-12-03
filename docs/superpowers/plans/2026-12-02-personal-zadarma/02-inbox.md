# Durable SMS inbox and shared webhook implementation plan

## Luna assignment

Implement stage 2 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). Can proceed alongside templates. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include internal/commands/sms_listener.go, internal/commands/sms.go, internal/client/pbx.go; add internal/inbox and a webhook command group. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Add optional private local SQLite storage and sms inbox list/show with stable local IDs, bounded keyset pagination and restrictive filesystem permissions. Choose a Go-compatible SQLite driver and document its build implications. Preserve stdout-only listening by default.
- [ ] Separate webhook inspect, URL replacement, hook enable/disable and clear from foreground listening. Preserve existing command aliases. Authenticate SMS before storing, commit before HTTP success, and expose write failures to the provider. Handle other enabled event types explicitly; document which require their existing consumer before taking over a shared URL.
- [ ] Test restart recovery, concurrent deliveries, storage failure, retention and partial remote updates. Identical real SMS can occur: use a documented stable provider ID if present, otherwise preserve arrivals and document possible duplicates. No invented dedupe key. Exercise old listen and set-webhook paths.
- [ ] Run `go test -race ./internal/inbox ./internal/commands ./internal/client`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

A signed SMS remains readable after restart. A preview explains effects on all enabled hooks. Document stable HTTPS operation and how to restore the prior webhook.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
