# Release engineering

codetective publishes three related artifacts:

1. **Engine release** in `Eng-Elias/codetective`: binaries, checksums, install script, and release notes.
2. **Container image** in GHCR: immutable version tag plus moving convenience tags.
3. **GitHub Action** in `Eng-Elias/codetective-action`: immutable action patch tags plus the moving `v1` major tag.

## Branching policy

The intended promotion flow is:

```text
feature branch → dev → qa → main
```

Until the maintainers are ready to promote v0.3 work to `main`, stable v0.3.x tags may be cut from `qa`. Once v0.3 is promoted, stable tags must be cut from `main`. The release workflow rejects a tag whose commit is not contained in either `origin/qa` or `origin/main`.

Prerelease tags such as `vX.Y.Z-rc.N` may be cut from `dev` only when intentionally tested outside the stable release path; do not use them for stable documentation examples.

## Engine release checklist

1. Start from current `dev`:

   ```sh
   git checkout dev
   git pull --ff-only origin dev
   git checkout -b release/vX.Y.Z
   ```

2. Update version references in:
   - `action.yml`
   - `action/install-codetective.sh`
   - `README.md`
   - `docs/CI.md`
   - `docs/examples/codetective-gitlab-ci.yml`
   - `docs/examples/Jenkinsfile`
   - `rules/VERSION` — the bundled ruleset version, stamped into reports
     as `ruleset_version` (markdown header + SARIF driver properties).
     Bump independently when only rules changed.

   Generate the changelog fragment with git-cliff (`cliff.toml` is
   committed):

   ```sh
   git cliff --latest --strip header
   ```

3. Verify locally:

   ```sh
   bash -n action/install-codetective.sh action/run-scan.sh
   make build
   go test ./...
   go vet ./...
   git diff --check
   ```

4. Open a PR to `dev` and require the normal checks: `build-test`, `docker-image`, `dogfood`, and the `codetective` status.
5. Merge to `dev`, then promote the same commit to `qa` through a PR. Do not tag stable releases before the commit is present on `qa` or `main`.
6. Tag and push:

   ```sh
   git checkout qa
   git pull --ff-only origin qa
   git tag vX.Y.Z
   git push origin vX.Y.Z
   ```

7. Monitor the tag-triggered release workflow:

   ```sh
   gh run list --repo Eng-Elias/codetective --workflow release.yml --limit 3
   ```

## Published image tags

Every stable engine release publishes:

```text
ghcr.io/eng-elias/codetective:vX.Y.Z   # immutable patch tag
ghcr.io/eng-elias/codetective:vX.Y     # moving minor tag
ghcr.io/eng-elias/codetective:vX       # moving major tag
ghcr.io/eng-elias/codetective:latest   # moving latest-stable tag
```

Recommend `vX.Y.Z` or a digest for reproducible CI. Moving tags are convenience channels.

## Release artifacts

Every tag release also publishes, per archive:

- `checksums.txt` — SHA256 for all archives
- `*.spdx.json` / `*.cyclonedx.json` — SBOMs (syft, SPDX + CycloneDX)
- `*.sig` + `*.pem` — cosign **keyless** signatures (Fulcio/Rekor via
  GitHub OIDC; the release workflow grants `id-token: write`)

The `release-dry-run` job in `ci.yml` runs
`goreleaser release --snapshot --clean --skip=sign,docker` on every PR,
so goreleaser config and cross-compile breakage surfaces before tagging.

### Verifying signatures and SBOMs

```sh
# cosign keyless verify — identity is the release workflow's OIDC cert
cosign verify-blob --bundle <asset>.sigstore.json \
  --certificate-identity-regexp 'https://github.com/Eng-Elias/codetective/.*' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' \
  <asset>

# SBOM sanity check
grype sbom:<asset>.spdx.json   # or: syft convert <asset>.cyclonedx.json -o spdx-json
```

## Channels

GitHub Releases + the GHCR image ship automatically with the tag — they
land first because package managers have human-review latency.

Homebrew/scoop/winget automation is **not wired into goreleaser yet** —
the tap/bucket repos don't exist and winget requires a PR to
`microsoft/winget-pkgs`. Until then:

- **Homebrew**: once `Eng-Elias/homebrew-tap` exists, add the `brews:`
  block (template in git history / ask) or hand-fill
  `packaging/homebrew/codetective.rb` with the release URL + sha256 and
  PR the tap.
- **Scoop**: same pattern with `packaging/scoop/codetective.json` and a
  bucket repo.
- **winget**: manifest PR to `microsoft/winget-pkgs` pointing at the
  GitHub release zip — manual per release.
- **.deb/.rpm**: optional; add an `nfpms` goreleaser section on demand —
  archives already bundle `rules/`.

## Air-gapped installs

`docs/AIRGAP.md` covers the offline kit: `TRIVY_AIRGAP=true` image build
(bakes the trivy DB), image tarball transfer, mirrored DB layout, and a
`--network none` verification recipe.

## Engine verification

Verify the release assets:

```sh
gh release view vX.Y.Z --repo Eng-Elias/codetective
curl -fLsS https://github.com/Eng-Elias/codetective/releases/download/vX.Y.Z/codetective_X.Y.Z_linux_amd64.tar.gz -o codetective.tgz
curl -fLsS https://github.com/Eng-Elias/codetective/releases/download/vX.Y.Z/checksums.txt -o checksums.txt
```

Verify the exact archive checksum, extract it, and run:

```sh
./codetective version
```

Verify the image:

```sh
docker pull ghcr.io/eng-elias/codetective:vX.Y.Z
docker run --rm ghcr.io/eng-elias/codetective:vX.Y.Z version
docker run --rm ghcr.io/eng-elias/codetective:vX.Y.Z list-scanners
```

## Action release process

The dedicated action repository is `Eng-Elias/codetective-action`. It uses the moving major tag `v1` for compatible action releases and immutable patch tags such as `v1.0.3`.

The action repository contains an automated `release-action` workflow. Dispatch it with:

- `codetective_version`: the engine version, for example `v0.3.3`
- `action_version`: the immutable action version, for example `v1.0.3`

The workflow verifies that the engine release asset and checksum exist, updates the default action version and documentation links, commits to the action repository, creates the immutable action tag, moves `v1`, and creates the action release.

If automation fails, perform the same steps manually and treat the failure as a release-engineering bug.

## End-to-end verification

Use `Eng-Elias/codetective-e2e-test`:

1. Run the publish-verification workflow for the release version.
2. Trigger the intentionally vulnerable PR fixture.
3. Confirm the action downloads the new engine version.
4. Confirm exactly one sticky comment remains.
5. Confirm SARIF upload or expected fallback behavior.
6. Confirm commit status matches the fixture threshold.
7. Confirm action outputs remain available to later `if: always()` steps.

## Rollback policy

Do not reuse or move immutable patch tags after public publication. Publish the next patch release instead. The moving tags `latest`, `vX`, `vX.Y`, and action `v1` may move forward to fixed compatible releases.
