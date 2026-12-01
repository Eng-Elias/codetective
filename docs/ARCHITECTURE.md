# Codetective Architecture (rebuild, Go)

One engine (`codetective` binary) drives all surfaces — desktop, CI,
SaaS workers run the same code.

## Pipeline stages

1. **runners** (`internal/runners`) — plugin interface over subprocess
   scanners: opengrep (LGPL — subprocess only), trivy, zizmor; optional
   plugins: gitleaks, osv-scanner, checkov, syft+grype. All emit SARIF.
2. **sarif** (`internal/sarif`) — parse + normalize (repo-relative paths,
   canonical severities, `scanner:rule` namespaced IDs).
3. **model** (`internal/model`) — canonical `Finding`; fingerprint
   `fpv1 = hash(path, line, rule)`; dedup merges provenance.
4. **diff** (`internal/diff`) — base..head changed-line sets; PR scans
   only report findings on added-side lines.
5. **report** (`internal/report`) — deterministic markdown/json/sarif.
6. **ai** (`internal/ai`) — provider adapters (OpenAI/Anthropic-compatible),
   opencode-based review agent (per-perspective skills), AI report
   reviewer (keep/drop verdicts).
7. **publish** (`internal/publish`) — provider interface; GitHub sticky
   comment first, GitLab next.

## Layout

```
cmd/codetective/   CLI (cobra): scan, init, version
internal/          engine packages (above)
rules/             our opengrep ruleset (MIT) — security + performance
packaging/         Dockerfile, install.sh, tools.lock (pinned scanners)
e2e/fixtures/      golden-test repos
```

## Conventions

- Exit codes: `0` clean, `1` findings above threshold, `2` tool error.
- Scanners are subprocesses; never link LGPL code.
- `gitleaks --redact` always. No AGPL tools.
- Parallel scanners — wall clock = max, not sum.
- Sticky comment via sentinel marker; SARIF upload only where free.
- Full design/plan: `rebuild_docs/` (local-only, gitignored).
