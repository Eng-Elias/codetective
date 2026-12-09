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
