# CLI interface implementation

1. In cmd/zadarma, configure version shorthand, bypass authentication for metadata/completion, and add runnable examples. Embed the canonical skill at the module root and implement its stdout exporter.
2. Implement doctor with an injectable balance probe and a bounded context; test missing credentials, dry-run, success, and redacted errors.
3. Update README.md and SKILL.md; add offline executable checks for help, versions, skill, and completion. Run Go tests, vet, and shell checks without live provider writes.
