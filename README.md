# mayfly

Run each GitHub Actions job in its own ephemeral Mirantis Agent Platform (MAP)
sandbox.

A mayfly lives for one day. A mayfly runner lives for one job.

## How it works

1. mayfly registers a GitHub
   [runner scale set](https://github.com/actions/scaleset) and listens to it
   with a long poll. It needs no inbound connection and no webhook.
2. For each job assigned to the scale set, mayfly gets a just-in-time (JIT)
   runner config from GitHub and creates a MAP sandbox that runs the runner
   with it.
3. The runner runs one job and exits. When GitHub reports the job as completed,
   mayfly deletes the sandbox.
4. Every minute, mayfly lists its sandboxes. It adopts the ones that still run
   (after a restart of mayfly) and deletes the ones that have finished (for
   example a runner that failed before it got a job).

One mayfly runs any number of scale sets, for example one for each runner
size. Workflows select one by its name:

```yaml
jobs:
  lint:
    runs-on: map-2-cores
  build:
    runs-on: map-8-cores
```

## Configuration

The environment holds the credentials and URLs:

| Variable | Default | Description |
|---|---|---|
| `GITHUB_URL` | required | Where the scale sets are registered: `https://github.com/<org>` or `https://github.com/<org>/<repo>` |
| `GITHUB_TOKEN` | | Personal access token |
| `GITHUB_APP_CLIENT_ID`, `GITHUB_APP_INSTALLATION_ID`, `GITHUB_APP_PRIVATE_KEY` | | GitHub App, instead of a token |
| `MAP_URL` | required | MAP URL, for example `https://map.example.com` |
| `MAP_TOKEN` | required | MAP API token |
| `MAP_PROJECT_ID` | required | Project that the runner sandboxes go in |
| `MAYFLY_CONFIG` | `/etc/mayfly/config.yaml` | Path of the config file |

The config file holds the scale sets. The [MAP example](#deploy-on-map) has
four, with the sizes of GitHub's hosted runners and Docker in each runner.
Each scale set has:

| Field | Default | Description |
|---|---|---|
| `name` | required | Scale set name, and the `runs-on` label |
| `runnerGroup` | `default` | Runner group of the scale set |
| `minRunners` | `0` | Spare runners that wait for jobs |
| `maxRunners` | `10` | Most runners at one time; `0` gives the default |
| `maxIdleMinutes` | `60` | Minutes that a runner waits for a job before mayfly replaces it, so that spare runners get a new runner image; `0` gives the default |
| `timeoutMinutes` | `360` | Minutes after creation (or after the last exec or ingress traffic) after which MAP stops and deletes a runner sandbox; `0` gives the default |
| `template` | required | The runner sandbox: a MAP sandbox spec, as the sandbox create API takes it |

mayfly adds `name`, `ACTIONS_RUNNER_INPUT_JITCONFIG` to `env`, its own
`labels`, `autoStopMinutes` and `autoDeleteMinutes` to the template. The size
of every runner of a scale set is the `cpu` and `memory` of its template. Put
parts that the scale sets share under `templates`, and merge them with YAML
anchors, as the example does.

The GitHub credentials need these permissions:

| Scale set on | Classic token | Fine-grained token or GitHub App |
|---|---|---|
| Repository | `repo` | Repository: *Administration* read and write |
| Organization | `admin:org` | Organization: *Self-hosted runners* read and write |

Prefer a fine-grained token or a GitHub App: a classic `repo` token can reach
all of your repositories.

The MAP API token must be an **admin** of the runner project, because it
creates and deletes sandboxes.

## Deploy on MAP

mayfly runs well as a MAP sandbox itself. Keep the GitHub token and the MAP
API token in MAP credentials. The policy's `envVarKey` sets `GITHUB_TOKEN` and
`MAP_TOKEN` to a placeholder, and the sandbox proxy injects the real tokens at
the network boundary, so the secrets never enter the sandbox. The config goes
in as a file.

```yaml
name: mayfly
image: ghcr.io/jakolehm/mayfly:latest
command: mayfly
cpu: 250m
memory: 256Mi
env:
  GITHUB_URL: https://github.com/my-org
  MAP_URL: https://map.example.com
  MAP_PROJECT_ID: <runner project id>
files:
  - path: /etc/mayfly/config.yaml
    content: |
      # mayfly config: one entry for each runner scale set. Workflows select one
      # with `runs-on: <name>`. The sizes follow GitHub's hosted runners: 4 GiB of
      # memory for each core.
      #
      # A template is a platform sandbox spec. mayfly adds the name,
      # ACTIONS_RUNNER_INPUT_JITCONFIG to env, its labels, autoStopMinutes and
      # autoDeleteMinutes to it.

      # Shared parts for the scale sets to merge with <<. mayfly does not read them.
      templates:
        runner: &runner
          image: ghcr.io/jakolehm/mayfly-runner:latest
          command: /usr/local/bin/mayfly-run
          scripts:
            - when: pre-start
              user: root
              description: mount the volume
              run: /usr/local/sbin/mount-volume
            - when: pre-start
              user: root
              description: start dockerd
              run: /usr/local/sbin/start-dockerd
          policy:
            name: mayfly-runner
            networkDefaultVerdict: deny
            allowedDomains:
              # GitHub, for the runner itself, checkouts, actions, caches and artifacts.
              - { pattern: github.com, verdict: allow, transport: direct }
              - { pattern: "*.github.com", verdict: allow, transport: direct }
              - { pattern: "*.githubusercontent.com", verdict: allow, transport: direct }
              - { pattern: "*.blob.core.windows.net", verdict: allow, transport: direct }
              - { pattern: ghcr.io, verdict: allow, transport: direct }
              # Docker Hub, for docker pull.
              - { pattern: docker.io, verdict: allow, transport: direct }
              - { pattern: "*.docker.io", verdict: allow, transport: direct }
              - { pattern: production.cloudflare.docker.com, verdict: allow, transport: direct }
              - { pattern: docker-images-prod.s3.dualstack.us-east-1.amazonaws.com, verdict: allow, transport: direct }
              # Add the hosts that your jobs need, for example the package
              # hosts of a distro: cdn.alpinelinux.org for Alpine.

      scaleSets:
        - name: map-2-cores
          maxRunners: 20
          template:
            <<: *runner
            cpu: "2"
            memory: 8Gi
            # The work folder and Docker's data go on a volume, which is
            # deleted with the runner. The root disk has only 10 GiB.
            volumes: [{ mountPath: /mnt/mayfly, size: 50Gi }]

        - name: map-4-cores
          template:
            <<: *runner
            cpu: "4"
            memory: 16Gi
            volumes: [{ mountPath: /mnt/mayfly, size: 75Gi }]

        - name: map-8-cores
          maxRunners: 5
          template:
            <<: *runner
            cpu: "8"
            memory: 32Gi
            volumes: [{ mountPath: /mnt/mayfly, size: 100Gi }]

        - name: map-16-cores
          maxRunners: 2
          template:
            <<: *runner
            cpu: "16"
            memory: 64Gi
            volumes: [{ mountPath: /mnt/mayfly, size: 150Gi }]
credentials:
  github-token:
    value: <personal access token>
    injections:
      - domain: api.github.com
        headerName: Authorization
        headerFormat: Bearer {value}
        rules:
          - method: POST
            path: /orgs/my-org/actions/runners/registration-token
  map-token:
    value: <MAP API token>
    injections:
      - domain: map.example.com
        headerName: Authorization
        headerFormat: Bearer {value}
policy:
  name: mayfly
  networkDefaultVerdict: deny
  allowedDomains:
    - { pattern: api.github.com, verdict: allow, transport: direct }
    - { pattern: "*.actions.githubusercontent.com", verdict: allow, transport: direct }
    - { pattern: map.example.com, verdict: allow, transport: direct }
  credentials:
    - credentialName: github-token
      envVarKey: GITHUB_TOKEN
    - credentialName: map-token
      envVarKey: MAP_TOKEN
```

Keep the `rules` on the GitHub token. One call of the scale set protocol goes
to `api.github.com/actions/runner-registration` with its own
`Authorization: RemoteAuth ...` header, and an injection without rules would
replace it. For a repository scale set, the path is
`/repos/<owner>/<repo>/actions/runners/registration-token`.

The MAP token needs no rule: it goes only to the MAP host.

Instead of an embedded credential, `credentialName` can name a project
credential. Its injection must have the same `POST` rule on the
registration-token path. `nexusctl credential create --inject` cannot set a
rule, so add it in the web UI.

### The runner command

The templates start the runner with `/usr/local/bin/mayfly-run`, not with
`run.sh`. It removes the variables that MAP gives each sandbox about the
sandbox itself (`PROJECT_ID`, `NEXUS_URL` and `NEXUS_MCP_URL`), so that jobs
do not get them. The CA variables and the env of the runner policy stay.

### Docker in jobs

Container jobs, service containers and `docker build` need a Docker daemon in
the runner sandbox. This works when MAP runs sandboxes on its KVM backend.
The runner image [`ghcr.io/jakolehm/mayfly-runner`](runner/Dockerfile) is the
`actions-runner` image with what is missing for that:

- `start-dockerd`, which the template runs as root before the runner starts.
  The runner itself stays the `runner` user. dockerd gives its socket to the
  `runner` group, because the sandbox does not apply supplementary groups.
- A `runc` wrapper, so that containers trust the MAP proxy too:
  - It mounts the sandbox CA bundle in `/dev/mayfly-ca.crt`, and on each file
    that the image has and names in a CA variable. It does not mount it in
    `/etc/ssl` or `/etc/pki`, also when a CA variable names a file there, so a
    step can still install or update `ca-certificates`.
  - It sets the CA variables that the sandbox has (`SSL_CERT_FILE`,
    `REQUESTS_CA_BUNDLE`, `NODE_EXTRA_CA_CERTS`, `CURL_CA_BUNDLE`,
    `GIT_SSL_CAINFO` and `AWS_CA_BUNDLE`) to the bundle, if the image or the
    caller does not set them. This includes `docker exec` processes.
  - A tool that reads only the standard CA path, and no CA variable, does not
    trust the proxy.
  - `docker build` works with the `docker` and the `docker-container` driver
    of buildx. In a BuildKit container, the wrapper takes the place of
    BuildKit's runc, so `RUN` steps get the CA too. The `kubernetes` and
    `remote` drivers, and a Docker daemon in a container, do not get it.
- `iptables`, for the container network.

### The work folder

Runners use `/home/runner/work` as their work folder, as GitHub-hosted runners
do. Cache keys and paths that hold the workspace path then match, so a cache
that a GitHub-hosted runner saved restores on a mayfly runner.

A microVM sandbox has a root disk of 10 GiB, which a large build fills. The
example templates put a volume on `/mnt/mayfly`, and the `mount-volume`
pre-start script mounts one part of it on `/home/runner/work` and one part on
`/var/lib/docker`. The work folder and Docker then share its space. Docker's
data is not in the work folder, because container jobs mount the work folder.

### The proxy variables

MAP sets `HTTPS_PROXY` and `HTTP_PROXY` in each runner sandbox, and `NO_PROXY`
with localhost. The runner image sets `NODE_USE_ENV_PROXY=1`, so that Node,
and the JavaScript actions that the runner runs with it, use them as curl,
git and Python do. Without it, actions such as `create-github-app-token` stop
with an error.

The proxy cannot reach the runner's Docker network. Node sends HTTP for
each host that is not in `NO_PROXY` to the proxy, also from test suites. A
job that connects to a service container, a kind node or another local
address by name or IP must add that name or IP to `NO_PROXY`. Node does not
accept CIDR ranges there.

### Tools in the runner image

The `actions-runner` image has git, curl, jq, python3, Docker and passwordless
`sudo`. `mayfly-runner` adds the tools that workflows usually expect from a
GitHub-hosted runner and that no `setup-*` action installs:

- Build tools: `build-essential`, `pkg-config`, `cmake`, `libssl-dev`
- Archives: `zip`, `xz-utils`, `bzip2`, `zstd`
- Files and network: `wget`, `rsync`, `file`, `git-lfs`, `dnsutils`,
  `iputils-ping`, `netcat-openbsd`
- `python3-pip`, `python3-venv`, `gh`, `yq` and the `docker compose` plugin
- `rustup` with no toolchain, so a job installs the toolchain its project pins

Node, Go, Java, kubectl, helm and the cloud CLIs are not in the image: install
them with their `setup-*` actions. A job can also
`sudo apt-get update && sudo apt-get install` what else it needs. As on a
GitHub-hosted runner, a job can write to `/usr/local/bin` without `sudo`.

These downloads need egress that the example runner policy does not give:
for example `static.rust-lang.org`, `index.crates.io` and `static.crates.io`
for Rust, `registry.npmjs.org` for npm, and the Ubuntu package hosts for
`apt-get`. A simple way is a rule that allows `GET` and `HEAD` to all hosts
(read-only internet). A git clone over HTTPS also sends a `POST` to
`git-upload-pack`, and Git LFS sends one to `info/lfs/objects/batch`. This
entry under `allowedDomains` allows clones and fetches from any git host, but
not pushes:

```yaml
- pattern: "*"
  verdict: allow
  transport: direct
  rules:
    - method: GET
    - method: HEAD
    - method: POST
      path: /**/git-upload-pack
    - method: POST
      path: /**/info/lfs/objects/batch
```

## Limits

- The JIT config is in the runner sandbox's environment, so the members of the
  runner project can read it. It works for one runner only.
- When mayfly is down, finished runner sandboxes stay until
  `timeoutMinutes` after they were created. A runner sandbox
  that failed without an exit code (state `error`, for example it could not
  start) stays until mayfly deletes it.
- GitHub stops sending jobs to a runner that is more than 30 days older than
  the latest runner release. Rebuild your runner image at least monthly; the
  image workflow here rebuilds `mayfly-runner` every week.
- A job is stopped when its runner sandbox is `timeoutMinutes`
  old, so a job on a spare runner gets up to `maxIdleMinutes` less time.
- mayfly replaces a runner that waits longer than `maxIdleMinutes`, and at
  start each idle runner from before the restart. It first removes the
  runner from GitHub, which GitHub refuses when the runner runs a job, so a
  running job is never stopped.
- mayfly never deletes a scale set. When you rename a scale set or change
  `GITHUB_URL`, delete the old scale sets in GitHub (*Settings → Actions →
  Runners*), or jobs that target them wait forever.
- Each runner asks the cluster for the `cpu` and `memory` of its template. On
  a small cluster, a job waits until a node has room.

## Development

```sh
mise install
go test -race ./...
```

## License

[MIT](LICENSE)
