# Codetective Ruleset

Our own opengrep rules for **security** and **performance** — authored
here, licensed MIT like the project. We deliberately do NOT pull the
Semgrep registry (its rules carry a restrictive license).

Layout: `rules/<language>/<category>.<name>.yaml`
Categories: `security`, `performance`, `correctness`, `style`.

Contributing: one rule per file, with `message`, `severity`, `metadata.category`,
and a fixture case under `e2e/fixtures/` that proves it fires.
