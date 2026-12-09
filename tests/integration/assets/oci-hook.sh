#!/bin/sh
set -eu
# Build hook for oci.toml: proves hooks run for container images.
echo built-by-hook > /etc/crampon-hook
