# Personal Zadarma and agentic voice roadmap

## Outcome

Use the personal CLI to administer owned numbers and SMS, and run a dedicated SIP extension that can answer or originate a call and hold a conversation. The first voice milestone is a repeatable, audible exchange with a scripted agent. Model-driven behavior follows after both call directions work.

## Starting point and design choices

The current workspace already contains the signed SMS listener, dry-run handling, and the live inbound SMS result. Preserve that work. Use Synthcaller at commit `0a73f01` in `/home/tam/Projects/Managbl/synthcaller` as a read-only reference. Inspect `internal/sip/client.go` for outbound setup and teardown, `internal/audio/pipeline.go` for PCMU conversion, `internal/engine/engine.go` for turn management and the README’s scripted scenarios for test input. Its Go internal packages belong to another module. Implement local interfaces or consume separately licensed, published dependencies. Changes to Synthcaller are outside this roadmap.

One Go CLI owns account commands and starts the long-running voice service. REST manages account configuration. SIP registration and dialogs establish calls. RTP carries audio. Both call directions feed one session interface, then scripted or model-backed speech processing. Chime is optional on the external test caller. Localtunnel provides an HTTPS webhook path only. Keep SMS and voice deployable independently.

## Delivery order

- [1. SMS templates and send results](../plans/2026-12-02-personal-zadarma/01-sms.md) — Independent of voice.
- [2. Durable SMS inbox and shared webhook](../plans/2026-12-02-personal-zadarma/02-inbox.md) — Can proceed alongside templates.
- [3. Personal number routing and voice configuration](../plans/2026-12-02-personal-zadarma/03-routing.md) — Independent of SMS; needed before a real inbound call.
- [4. Established call and two-way media](../plans/2026-12-02-personal-zadarma/04-media.md) — First voice implementation stage; independent of account routing.
- [5. Registered inbound service and scripted call](../plans/2026-12-02-personal-zadarma/05-answer.md) — Requires media; live gate also requires routing.
- [6. Outbound scripted calling](../plans/2026-12-02-personal-zadarma/06-dial.md) — Requires established-call and scripted responder stages.
- [7. Conversational engine for both directions](../plans/2026-12-02-personal-zadarma/07-agent.md) — Requires inbound and outbound scripted baselines.
- [8. Personal deployment and release acceptance](../plans/2026-12-02-personal-zadarma/08-operate.md) — Requires both calling directions; inbox is optional for a voice-only deployment.

For the shortest path to agentic voice, start routing and media work, then complete stages 5–8. The SMS stages can ship independently. Each plan names proposed files, existing integration points, regression checks and a handoff condition.

## Evidence and operating limits

Use a dedicated test extension and controlled call endpoints. Keep one live call at a time initially. Confirm SIP host, credentials, negotiated codec, network reachability, encryption support and audio in both directions on the selected account. Treat AWS speech services as a configurable initial backend. A successful registration, answered status or webhook alone does not establish two-way audio. Document separately what ran with fixtures, what ran over the provider, and what actually used speech services.

Record a sanitized snapshot of the current route before approved live changes. Dry-run each mutation, obtain the approvals required by AGENTS.md, and review the restore request before executing it. Earlier permission for an SMS test does not cover voice calls, number routing, cloud resources or ongoing recording. A release should identify any remaining live gates.

Provider contract reference: [Zadarma API and webhook documentation](https://zadarma.com/en/support/api/).
