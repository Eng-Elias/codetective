# codetective engine image — the CI/self-host entry point.
# Scanners (opengrep, trivy, zizmor) are baked in at pinned versions;
# trivy's DB downloads on first scan (mount /root/.cache/trivy to cache).
#
# Build:  goreleaser (copies pre-built binary as ./codetective)
# Manual: docker build -f packaging/Dockerfile -t codetective .
FROM debian:bookworm-slim

ARG OPENGREP_VERSION=v2.1.0
ARG TRIVY_VERSION=v0.76.2
ARG ZIZMOR_VERSION=v1.33.1

RUN apt-get update && apt-get install -y --no-install-recommends git curl ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && cd /usr/local/bin \
 && curl -sSfL "https://github.com/opengrep/opengrep/releases/download/${OPENGREP_VERSION}/opengrep_linux_x86" -o opengrep \
 && chmod +x opengrep \
 && curl -sSfL "https://github.com/aquasecurity/trivy/releases/download/${TRIVY_VERSION}/trivy_${TRIVY_VERSION#v}_Linux-64bit.tar.gz" | tar -xz trivy \
 && curl -sSfL "https://github.com/zizmorcore/zizmor/releases/download/${ZIZMOR_VERSION}/zizmor-x86_64-unknown-linux-gnu.tar.gz" | tar -xz zizmor \
 && ls -la opengrep trivy zizmor

# explicit trivy DB cache location — mount a volume here to avoid
# re-downloading the vulnerability DB on every scan:
#   docker run -v codetective-trivy-cache:/cache/trivy ...
ENV TRIVY_CACHE_DIR=/cache/trivy

COPY codetective /usr/local/bin/codetective
COPY rules /usr/local/bin/rules

WORKDIR /scan
ENTRYPOINT ["codetective"]
CMD ["scan", "."]
