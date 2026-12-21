# The actions-runner image already has dockerd, containerd and runc.
FROM ghcr.io/actions/actions-runner:latest
USER root
# actions/cache uses zstd when it is there, as on GitHub-hosted runners. With
# gzip the cache version differs, and caches saved on those runners do not match.
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends iptables jq zstd \
 && rm -rf /var/lib/apt/lists/*
COPY runc start-dockerd /usr/local/sbin/
# Docker mounts /etc/hosts during build and run, so the image's file is
# empty. A MAP sandbox uses the image's file as it is.
COPY hosts /etc/hosts
USER runner
