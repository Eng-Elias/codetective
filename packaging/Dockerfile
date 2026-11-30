# codetective engine image — the CI/self-host entry point.
# Scanners (opengrep, trivy, zizmor) are baked in at pinned versions;
# trivy's DB downloads on first scan (mount /root/.cache/trivy to cache).
#
# Build:  goreleaser (copies pre-built binary as ./codetective)
# Manual: docker build -f packaging/Dockerfile -t codetective .
FROM alpine:3.21

ARG OPENGREP_VERSION=v2.1.0
ARG TRIVY_VERSION=v0.76.2
ARG ZIZMOR_VERSION=v1.33.1

RUN apk add --no-cache git curl ca-certificates \
 && cd /usr/local/bin \
 && curl -sSfL "https://github.com/opengrep/opengrep/releases/download/${OPENGREP_VERSION}/opengrep_manylinux_x86" -o opengrep \
 && chmod +x opengrep \
 && curl -sSfL "https://github.com/aquasecurity/trivy/releases/download/${TRIVY_VERSION}/trivy_${TRIVY_VERSION#v}_Linux-64bit.tar.gz" | tar -xz trivy \
 && curl -sSfL "https://github.com/zizmorcore/zizmor/releases/download/${ZIZMOR_VERSION}/zizmor-x86_64-unknown-linux-gnu.tar.gz" | tar -xz zizmor \
 && ls -la opengrep trivy zizmor

COPY codetective /usr/local/bin/codetective
COPY rules /usr/local/bin/rules

WORKDIR /scan
ENTRYPOINT ["codetective"]
CMD ["scan", "."]
