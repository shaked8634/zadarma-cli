# Zadarma CLI interfaces

Keep existing API commands and mutation behavior. Exempt Cobra's completion commands and the new metadata/diagnostic commands from the global credential requirement, but keep normal flag validation. Embed the repository's canonical SKILL.md and export it verbatim. Match -v to --version, preserving dev and release injection. Add runnable help and document headless use. Doctor reports local credential presence and optionally runs a bounded read-only balance request; it reports failed/skipped checks without printing any provider payload or secrets and honors dry-run.
