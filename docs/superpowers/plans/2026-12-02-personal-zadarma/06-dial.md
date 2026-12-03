# Outbound scripted calling implementation plan

## Luna assignment

Implement stage 6 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). Requires established-call and scripted responder stages. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include add outbound dialog handling to internal/voice/sip and voice dial to internal/commands/voice.go. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Implement voice dial --to <number> using a configured SIP identity and the same media/session interface as inbound. Normalize validated destination, enforce caller-selected destination and call deadline, distinguish rejection, busy, no answer, answer and remote hangup. Produce stable JSON events with one terminal result.
- [ ] Support SIP authentication challenges within one setup transaction. Keep provisional responses separate from answer. Handle cancellation before answer and the late-answer race (ACK then BYE if necessary). Prevent application-level redial after timeout or ambiguous outcome.
- [ ] Use a mock callee and registrar to test challenge, rejection, unanswered timeout, remote hangup and cancellation. Verify the dry-run opens zero sockets and shows billable intent and destination. For live testing use a separate controlled answering endpoint; Synthcaller is outgoing-only.
- [ ] Run `go test -race ./internal/voice/... ./internal/commands ./cmd/zadarma`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

The agent dials a controlled endpoint, audio is intelligible in both directions, and the resources are released. Record the approved destination in masked form, elapsed duration and observed provider outcome.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
