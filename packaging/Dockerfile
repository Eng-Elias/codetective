# codetective engine image — the CI/self-host entry point.
# Scanners (opengrep, trivy, zizmor) are baked in at pinned versions and
# SHA256-verified from packaging/tools.lock. Trivy's DB downloads on first
# scan; mount /cache/trivy to reuse it across runs.
#
# Air-gapped build:  docker build -f packaging/Dockerfile \
#     --build-arg TRIVY_AIRGAP=true -t codetective:airgap .
# bakes the trivy vulnerability DB into the image so scans work with
# --network none (see docs/AIRGAP.md).
#
# Goreleaser builds copy the release binary as ./codetective.
# Manual: docker build -f packaging/Dockerfile -t codetective .
ARG TRIVY_AIRGAP=false
FROM debian:trixie-slim AS scanner-download
ARG TRIVY_AIRGAP

COPY packaging/tools.lock /tmp/codetective-tools.lock

WORKDIR /tmp

RUN apt-get update && apt-get install -y --no-install-recommends curl ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && case "$(uname -m)" in \
      x86_64|amd64) \
        OPENGREP_ASSET=opengrep_linux_x86; HASH_FIELD=3; \
        TRIVY_ASSET_SUFFIX=Linux-64bit; \
        ZIZMOR_ASSET=zizmor-x86_64-unknown-linux-gnu.tar.gz ;; \
      aarch64|arm64) \
        OPENGREP_ASSET=opengrep_linux_aarch64; HASH_FIELD=4; \
        TRIVY_ASSET_SUFFIX=Linux-ARM64; \
        ZIZMOR_ASSET=zizmor-aarch64-unknown-linux-gnu.tar.gz ;; \
      *) echo "unsupported architecture: $(uname -m)" >&2; exit 2 ;; \
    esac \
 && OPENGREP_VERSION=$(awk '$1 == "opengrep" { print $2 }' /tmp/codetective-tools.lock) \
 && TRIVY_VERSION=$(awk '$1 == "trivy" { print $2 }' /tmp/codetective-tools.lock) \
 && ZIZMOR_VERSION=$(awk '$1 == "zizmor" { print $2 }' /tmp/codetective-tools.lock) \
 && OPENGREP_SHA=$(awk -v field="$HASH_FIELD" '$1 == "opengrep" { print $field }' /tmp/codetective-tools.lock) \
 && TRIVY_SHA=$(awk -v field="$HASH_FIELD" '$1 == "trivy" { print $field }' /tmp/codetective-tools.lock) \
 && ZIZMOR_SHA=$(awk -v field="$HASH_FIELD" '$1 == "zizmor" { print $field }' /tmp/codetective-tools.lock) \
 && TRIVY_ASSET="trivy_${TRIVY_VERSION#v}_${TRIVY_ASSET_SUFFIX}.tar.gz" \
 && mkdir -p /opt/codetective-scanners \
 && curl -fLsS "https://github.com/opengrep/opengrep/releases/download/${OPENGREP_VERSION}/${OPENGREP_ASSET}" -o opengrep.download \
 && echo "${OPENGREP_SHA}  opengrep.download" | sha256sum -c - \
 && install -m 0755 opengrep.download /opt/codetective-scanners/opengrep \
 && curl -fLsS "https://github.com/aquasecurity/trivy/releases/download/${TRIVY_VERSION}/${TRIVY_ASSET}" -o trivy.download \
 && echo "${TRIVY_SHA}  trivy.download" | sha256sum -c - \
 && tar -xzf trivy.download -C /opt/codetective-scanners trivy \
 && curl -fLsS "https://github.com/zizmorcore/zizmor/releases/download/${ZIZMOR_VERSION}/${ZIZMOR_ASSET}" -o zizmor.download \
 && echo "${ZIZMOR_SHA}  zizmor.download" | sha256sum -c - \
 && tar -xzf zizmor.download -C /opt/codetective-scanners zizmor \
 && rm -f opengrep.download trivy.download zizmor.download /tmp/codetective-tools.lock \
 && mkdir -p /opt/trivy-db/db \
 && if [ "$TRIVY_AIRGAP" = "true" ]; then \
      /opt/codetective-scanners/trivy --cache-dir /opt/trivy-db image --download-db-only --no-progress; \
    fi \
 && /opt/codetective-scanners/opengrep --version \
 && /opt/codetective-scanners/trivy --version \
 && /opt/codetective-scanners/zizmor --version

FROM debian:trixie-slim

RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system codetective \
 && useradd --system --gid codetective --uid 10001 --create-home codetective \
 && mkdir -p /cache/trivy /scan \
 && chown -R codetective:codetective /cache/trivy /scan

COPY --from=scanner-download /opt/codetective-scanners/opengrep /usr/local/bin/opengrep
COPY --from=scanner-download /opt/codetective-scanners/trivy /usr/local/bin/trivy
COPY --from=scanner-download /opt/codetective-scanners/zizmor /usr/local/bin/zizmor
# TRIVY_AIRGAP=true builds ship db/trivy.db + metadata.json under
# /cache/trivy/db; normal builds get an empty dir (harmless — trivy
# manages its own cache). chown keeps the cache writable for the
# codetective user.
COPY --from=scanner-download /opt/trivy-db/db /cache/trivy/db
RUN chown -R codetective:codetective /cache/trivy

# Explicit trivy DB cache location — mount a volume here to avoid
# re-downloading the vulnerability DB on every scan:
#   docker run -v codetective-trivy-cache:/cache/trivy ...
ENV TRIVY_CACHE_DIR=/cache/trivy

COPY codetective /usr/local/bin/codetective
COPY rules /usr/local/bin/rules

USER codetective
WORKDIR /scan
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD codetective version >/dev/null || exit 1
ENTRYPOINT ["codetective"]
CMD ["scan", "."]
