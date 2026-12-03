# Personal number routing and voice configuration implementation plan

## Luna assignment

Implement stage 3 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). Independent of SMS; needed before a real inbound call. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include internal/client/phone.go, internal/client/sip.go, internal/client/pbx.go, internal/commands/phone.go, internal/commands/sip.go, cmd/zadarma/main.go. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Implement phone route show/set for an owned DID and canonical SIP destination using the documented direct-number assignment contract. Show the current target live; dry-run shows only locally known values. Expose forwarding status and change separately with its documented scope and conditions.
- [ ] Introduce separate SIP credentials for the voice commands that follow. Keep REST credentials scoped to account administration. Document selection of an existing dedicated extension, register host, permitted caller ID, and previous route. Make credentials and SIP authorization headers ineligible for diagnostics.
- [ ] Mock the provider and check exact method, path, and form parameters, missing or invalid IDs, failure after a successful write, and read-back mismatch. Build restoration preview from a validated prior route. Never retry routing writes automatically.
- [ ] Run `go test ./internal/client ./internal/commands ./cmd/zadarma`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

An operator can inspect the current destination, preview a temporary test route and preview restoration. Live changes require approval for the identified DID.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
