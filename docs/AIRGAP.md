# Air-gapped installs

Codetective runs fully offline once its inputs are local: the engine
binary, the scanner binaries, the trivy vulnerability DB, and the bundled
`rules/` ruleset. This page covers getting all four onto a networkless
host.

## What the image already contains

`ghcr.io/eng-elias/codetective` bakes in, at pinned versions from
`packaging/tools.lock` (SHA256-verified at build time):

- `codetective` binary (this repo's release)
- `opengrep`, `trivy`, `zizmor` scanner binaries
- `rules/` — our MIT-licensed ruleset
- `git` (needed for diff scoping)

The default image downloads trivy's vulnerability DB on first scan. For
air-gapped use, build the **airgap variant** which bakes the DB in:

```sh
docker build -f packaging/Dockerfile \
  --build-arg TRIVY_AIRGAP=true \
  -t codetective:airgap .
```

This runs `trivy image --download-db-only` during the build and seeds
`/cache/trivy/db/{trivy.db,metadata.json}`. The DB is a snapshot — refresh
the image periodically; trivy flags stale data in reports.

> **Size note:** the trivy DB is ~2 GB uncompressed, so the airgap image
> is roughly 2 GB larger than the standard one. If the host already has
> the standard image, prefer shipping the DB separately (below) and
> mounting it into `/cache/trivy` — the tarball is far smaller than a
> full image export.

## Shipping the kit to an isolated network

1. **Image tarball** — on a connected machine:

   ```sh
   docker pull codetective:airgap   # or build as above
   docker save codetective:airgap | gzip > codetective-airgap.tar.gz
   ```

   Transfer via your approved media/process, then:

   ```sh
   docker load < codetective-airgap.tar.gz
   ```

2. **Trivy DB (alternative to the baked image)** — if you can't rebuild
   the image, mirror the DB separately:

   ```sh
   # connected host — produces metadata.json + trivy.db
   trivy image --cache-dir ./trivy-cache --download-db-only
   tar -czf trivy-db.tar.gz -C trivy-cache/db .
   ```

   or pull the OCI artifact directly: `oras pull ghcr.io/aquasecurity/trivy-db:2`
   (yields `db.tar.gz` → extract → `trivy.db` + `metadata.json`).

   On the air-gapped host, place them at `$TRIVY_CACHE_DIR/db/` (the
   image defaults `TRIVY_CACHE_DIR=/cache/trivy`).

3. **Rules bundle** — already inside the image at `/usr/local/bin/rules`.
   Release archives (`codetective_*_*.tar.gz`) also bundle `rules/` next
   to the binary; binary installs find it automatically.

## Running a scan offline

```sh
docker run --rm --network none \
  -v /path/to/repo:/scan \
  -e TRIVY_CACHE_DIR=/cache/trivy \
  codetective:airgap \
  scan /scan --scanners opengrep,trivy,zizmor
```

To keep trivy from attempting any network access, add to the scanned
repo's `codetective.yaml` (or pass via your CI config):

```yaml
scanners:
  args:
    trivy: "--skip-db-update --skip-java-db-update --offline-scan"
```

(`scanners.args` forwards extra arguments to the scanner binary — see
CONFIG.md.)

Notes:

- `--skip-db-update` stops trivy revalidating the DB over the network;
  `--offline-scan` stops Maven Central lookups for Java deps (embedded
  checks still cover misconfig — see trivy's air-gap docs).
- Persist the DB across container runs with `-v trivy-cache:/cache/trivy`
  or rebuild the image when the DB ages out.
- AI-review/triage stages need an LLM endpoint — on an air-gapped host
  point `llm.base_url` at an internal OpenAI-compatible endpoint, or run
  deterministic-only (`--ai-review off --triage off`).
- zizmor and opengrep need no network. gitleaks (if enabled) is fully
  local too.

## Verifying offline operation

```sh
docker run --rm --network none codetective:airgap list-scanners
# expect: opengrep, trivy, zizmor all "found"

docker run --rm --network none \
  -v "$PWD/e2e/fixtures/vulnapp:/scan" \
  codetective:airgap scan /scan --scanners opengrep --fail-on never
```

A clean exit (0 or findings-based 1, never 2 for network errors) confirms
the kit is complete.
