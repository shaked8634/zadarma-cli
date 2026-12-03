# Personal deployment and release acceptance implementation plan

## Luna assignment

Implement stage 8 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). Requires both calling directions; inbox is optional for a voice-only deployment. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include README.md, SKILL.md, deployment example and voice integration fixtures. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Document running under a service manager with restart backoff, separate secrets, stable addressing and an explicit supported NAT topology. Distinguish HTTPS SMS/event delivery from SIP signaling and RTP media. Report registration health, active calls and audio packet counts without storing speech by default.
- [ ] Surface structured events for ringing, answer, media timeout, completion and failure. Correlate by local call ID and map provider IDs only where demonstrated. Define cleanup on SIGTERM and a documented return to the previous route. Add a separate opt-in live test entry point and keep default CI offline.
- [ ] Run race tests, vet, build, dependency scan and controlled restart while idle and during a call. Exercise inbound, outbound, interruption, one-way media and restore/read-back. Verify SMS compatibility locally. Record a matrix of local, provider and cloud tests with dates, costs if reported, and skipped checks.
- [ ] Run `go test -race ./... && go vet ./... && go build ./cmd/zadarma && govulncheck ./...`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

An operator can restart the service, determine whether registration and media are healthy, and revert routing. Distinguish observed provider behavior from mock-only coverage in the release notes.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
