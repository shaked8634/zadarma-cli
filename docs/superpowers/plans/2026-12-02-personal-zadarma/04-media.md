# Established call and two-way media implementation plan

## Luna assignment

Implement stage 4 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). First voice implementation stage; independent of account routing. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include add internal/voice/session.go, internal/voice/media and loopback tests; go.mod and go.sum. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Define a direction-neutral session with context-bound receive/send of PCM frames, remote hangup notification, and idempotent close. Specify sample rate, frame length, ownership and backpressure. Use 20 ms frames and mono PCM16 at 16 kHz inside the conversation engine.
- [ ] Build the Go SIP/RTP adapter seam; evaluate sipgo from the reference checkout, pin a version compatible with this module and review its license. Negotiate supported SDP payloads explicitly; start with PCMU, add PCMA if the target requires it. Convert RTP clock rate to/from PCM and pace outbound packets. Keep address binding distinct from advertised media address.
- [ ] Use two local UDP peers with known tone fixtures in both directions. Assert negotiated payload, timestamp increments, sequence wrap, malformed/late packets, unsupported codec rejection and goroutine/socket cleanup. Include a deliberately one-way fixture that must fail the acceptance check.
- [ ] Run `go test -race ./internal/voice/...`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

Independent peers recover both test tones. Record codec, duration and packet counts. No AWS account, microphone or provider registration required.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
