# Third-Party Notices

Codetective invokes external scanners as unmodified subprocesses.
They are not linked into the codetective binary.

## opengrep — LGPL-2.1
- https://github.com/opengrep/opengrep
- Distributed unmodified; license text at the link above.
- Invocation is via subprocess only, which does not extend LGPL
  obligations to codetective itself. We do not use the Semgrep
  registry rules (restrictive license) — scans run against our own
  ruleset in `rules/` (MIT).

## trivy — Apache-2.0
- https://github.com/aquasecurity/trivy

## zizmor — MIT
- https://github.com/zizmorcore/zizmor
