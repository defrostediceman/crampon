# Crampon for Podman, Docker or any OCI runtime: builds bring their own image
# tools, so this holds only Crampon and CA certificates. Build it with
# `just container`.
FROM docker.io/library/alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
ARG TARGETARCH
RUN apk add --no-cache ca-certificates
COPY dist/crampon-linux-${TARGETARCH} /usr/local/bin/crampon
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/crampon"]
CMD ["build"]
