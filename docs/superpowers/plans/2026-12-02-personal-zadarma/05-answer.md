# Registered inbound service and scripted call implementation plan

## Luna assignment

Implement stage 5 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). Requires media; live gate also requires routing. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include add internal/voice/sip registration and inbound dialog handling, internal/voice/scripted, internal/commands/voice.go; wire cmd/zadarma/main.go. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Implement voice serve with a previously configured test extension, one concurrent call and scripted mode. Support digest challenges, refresh before registration expiry, transient failure with bounded backoff, unregister on shutdown where possible, and appropriate busy response. Keep registration and dialog states separate.
- [ ] Handle INVITE, negotiated media, ACK, CANCEL before answer, retransmissions and BYE from either peer. Send a prerecorded greeting, collect a short caller utterance and echo it back using the shared session. The initial scripted echo can replay buffered audio; it need not depend on cloud recognition.
- [ ] Mock registrar and user agent. Test failed auth, renewal, busy second caller, remote hangup during greeting, re-registration and a second successful call. Use Synthcaller direct SIP as an independent caller in a reachable test network. Compare unique phrase/audio at its receiving side. Document NAT, firewall, port range and offline/busy routing.
- [ ] Run `go test -race ./internal/voice/... ./internal/commands ./cmd/zadarma`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

After operator-approved temporary routing, an external caller hears the greeting and its phrase returned through Zadarma; repeat after hangup. Restore and read back the prior route unless continued use was requested.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
