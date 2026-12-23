# The actions-runner image already has dockerd, containerd and runc. The
# packages below are the tools that workflows usually expect from a
# GitHub-hosted runner and that no setup-* action installs.
FROM ghcr.io/actions/actions-runner:latest
USER root
# apt over HTTPS: a MAP runner policy can refuse plain HTTP, and the Ubuntu
# archive serves both.
# zstd: actions/cache uses it when it is there, as on GitHub-hosted runners.
# With gzip the cache version differs, and caches saved on those runners do
# not match.
# The apt lists stay in the image, as on GitHub-hosted runners: actions that
# cache apt packages read them with apt-cache before they install anything.
# The weekly image build keeps them recent.
RUN sed -i '/^URIs:/s#http://#https://#' /etc/apt/sources.list.d/ubuntu.sources \
 && mkdir -p -m 755 /etc/apt/keyrings \
 && curl -fsSL -o /etc/apt/keyrings/githubcli-archive-keyring.gpg https://cli.github.com/packages/githubcli-archive-keyring.gpg \
 && echo "deb [signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/github-cli.list \
 && apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    iptables jq zstd \
    build-essential pkg-config cmake libssl-dev \
    zip xz-utils bzip2 wget rsync file git-lfs \
    dnsutils iputils-ping netcat-openbsd \
    python3-pip python3-venv \
    gh
ARG TARGETARCH
ARG COMPOSE_VERSION=v5.8.1
ARG YQ_VERSION=v4.55.1
# A static jq for the runc wrapper, which also runs in Alpine BuildKit containers.
ARG JQ_VERSION=jq-1.8.2
RUN case "$TARGETARCH" in \
      amd64) compose=x86_64 jq_sha256=b1c22172dd303f3be49e935aa56aa48a8b7a46e0bc838b4997d3bb451495870f ;; \
      arm64) compose=aarch64 jq_sha256=8b85c817833814ddca00a144c33705546355afccf0cf39b188f3cdb48b852309 ;; \
      *) exit 1 ;; \
    esac \
 && mkdir -p /usr/local/lib/docker/cli-plugins \
 && curl -fsSL -o /usr/local/lib/docker/cli-plugins/docker-compose \
    "https://github.com/docker/compose/releases/download/${COMPOSE_VERSION}/docker-compose-linux-${compose}" \
 && curl -fsSL -o /usr/local/bin/yq \
    "https://github.com/mikefarah/yq/releases/download/${YQ_VERSION}/yq_linux_${TARGETARCH}" \
 && curl -fsSL -o /usr/local/sbin/mayfly-jq \
    "https://github.com/jqlang/jq/releases/download/${JQ_VERSION}/jq-linux-${TARGETARCH}" \
 && echo "$jq_sha256  /usr/local/sbin/mayfly-jq" | sha256sum -c - \
 && chmod 755 /usr/local/lib/docker/cli-plugins/docker-compose /usr/local/bin/yq /usr/local/sbin/mayfly-jq
COPY runc start-dockerd mount-volume /usr/local/sbin/
COPY mayfly-run /usr/local/bin/
# Workflows install tools to /usr/local/bin without sudo, as they can on a
# GitHub-hosted runner.
RUN chown runner:runner /usr/local/bin
# Docker mounts /etc/hosts during build and run, so the image's file is
# empty. A MAP sandbox uses the image's file as it is.
COPY hosts /etc/hosts
USER runner
# rustup with no toolchain: a job installs the one that its project pins.
RUN curl -fsSL https://sh.rustup.rs | sh -s -- -y --no-modify-path --default-toolchain none --profile minimal
ENV PATH="/home/runner/.cargo/bin:${PATH}"
# MAP sets HTTP(S)_PROXY in the sandbox. Node ignores them without this, and
# actions such as create-github-app-token then stop with an error.
ENV NODE_USE_ENV_PROXY=1
