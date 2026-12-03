# Stage 8 local acceptance record

Date: 2026-12-03

## Verification matrix

| Area | Verification | Result |
|---|---|---|
| Restart and cleanup | `go test -race ./internal/voice/sip -run 'ControlledRestart|ConversationSynthetic' -count=1` | Pass. Local inbound service stopped/restarted while idle and during a mock call; SIP and RTP sockets could be rebound. Mock registrar lifecycle tests verified bounded retry and unregister. |
| Call/media health | `go test -race ./...` | Pass. Local inbound/outbound peers exercised SIP call states, interruption, two-way RTP, cleanup, local call IDs and sent/received packet counts. |
| SMS regression | `go test -race ./internal/commands ./internal/client -run 'SMS|Sms|sms' -count=1` | Pass. SMS command/client tests remain green. |
| Static/build checks | `go vet ./...`; `go build -o /tmp/zadarma-stage8 ./cmd/zadarma`; `go mod tidy -diff`; `git diff --check` | Pass. |
| CLI compatibility | `voice serve --help`, `voice dial --help`, `sms templates --help`, `completion bash`, `skill`; `cmp SKILL.md /tmp/stage8-skill.md` | Pass. Both voice dry-run previews and an SMS dry-run emitted parseable JSON with empty stderr; previews opened no sockets or files and made no provider calls. |
| Dependency scan | `govulncheck ./...` | Pass after upgrading `github.com/emiago/sipgo` to v1.4.3 and `github.com/gobwas/ws` to v1.5.0. The initial scan reported GO-2026-6940, GO-2026-6559, and GO-2026-6550. The rerun reported no vulnerabilities. |

## Scope and open gates

All call, registrar, restart, media, and SMS verification used local mocks or
synthetic data. No live SIP registration, call, route mutation/read-back,
cloud-provider request, release, push, or deployment was performed; no costs
were incurred. Actual provider behavior, paid call audio, production NAT,
systemd operation on the target host, and a live route restore/read-back remain
unverified and need operation-specific approval and credentials/endpoints.

The patched SIP dependency raised the minimum Go version to 1.26. The test and release workflows now select Go 1.26. The race suite, vet, and build passed locally after the upgrade.
