# SMS templates and send results implementation plan

## Luna assignment

Implement stage 1 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). Independent of voice. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include internal/client/sms.go, internal/commands/sms.go, internal/client/client.go. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Expose sms templates with language, skip and limit (0-based offset, limit 1–1000); preview and sign GET /v1/sms/templates/. Preserve category, template ID, language when present and literal placeholders. Pass optional language through sms send. Keep existing send JSON fields.
- [ ] Distinguish full success, denied recipients, partial acceptance and uncertain transport failure. Expose bounded, escaped provider reasons without logging the full response. Keep accepted counts visible on partial success and never resubmit the entire request automatically.
- [ ] Use httptest fixtures for an unwrapped template list, percent/Unicode text, HTTP 400, partial acceptance and 429. Compare previews with actual signed parameters. Confirm existing single-recipient callers still work.
- [ ] Run `go test ./internal/client ./internal/commands -run 'Template|SMS'`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

A user can find a template, preview a send, and see which recipients were accepted. The earlier free-text 400 and later template success did not isolate the reason for rejection.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
