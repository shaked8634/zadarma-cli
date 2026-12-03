# Conversational engine for both directions implementation plan

## Luna assignment

Implement stage 7 of the [personal Zadarma roadmap](../../specs/2026-12-02-personal-zadarma.md). Requires inbound and outbound scripted baselines. Read AGENTS.md and inspect the current diff before editing. Preserve work already present. Proposed code and test locations include add internal/voice/conversation and speech provider adapters; extend internal/commands/voice.go. Put focused regression tests beside the modified packages.

## Work and verification

- [ ] Inspect the normal command entry points and existing test seams. Capture a failing regression for the first observable behavior below.
- [ ] Define streaming transcription, responder and speech-synthesis interfaces around the session PCM contract. Implement a deterministic responder first. Use AWS Transcribe, Bedrock and Polly as the proposed first backend following Synthcaller; configure region, voice and model explicitly and inject fake clients in tests.
- [ ] Start inbound sessions with an answering greeting and outbound sessions with a caller introduction. Support silence timeout, partial/final transcripts, interruption of playback, cancellation of stale model/TTS responses, bounded buffers, call duration and per-call isolation. Start with conversation and hangup actions only. Caller speech cannot authorize account configuration or additional calls.
- [ ] Use scripted speech events to test interruption mid-sentence, late model output after a new turn, empty recognition, provider outage and hangup during synthesis. Verify a fresh call has no previous transcript. Keep recordings/transcripts opt-in and document where audio and text travel.
- [ ] Run `go test -race ./internal/voice/... ./internal/commands`. For public CLI changes, check leaf help, dry-run, JSON stdout/stderr separation, completion and the exported skill. For live-capable commands, exercise previews without credentials or side effects.
- [ ] Report the diff, exact commands, observed results, and outstanding live gates. Keep any real credential, destination, audio and transcript out of committed fixtures.

## Acceptance and handoff

With the conversational backend enabled, complete one approved call in each direction: hear the unique phrase, answer contextually, handle one interruption, then hang up. Report turn latency and recognition errors separately from SIP results.

Local fixture coverage is required before a live trial. Obtain operation-specific approval for provider writes or billable tests under AGENTS.md. If live access is unavailable, report the local result and leave the live gate open.
