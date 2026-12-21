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

Workflows select the runners by the scale set name:

```yaml
jobs:
  build:
    runs-on: map
```

## Configuration

| Variable | Default | Description |
|---|---|---|
| `GITHUB_URL` | required | Where the scale set is registered: `https://github.com/<org>` or `https://github.com/<org>/<repo>` |
| `GITHUB_TOKEN` | | Personal access token |
| `GITHUB_APP_CLIENT_ID`, `GITHUB_APP_INSTALLATION_ID`, `GITHUB_APP_PRIVATE_KEY` | | GitHub App, instead of a token |
| `MAYFLY_SCALE_SET_NAME` | required | Scale set name, and the `runs-on` label |
| `MAYFLY_RUNNER_GROUP` | `default` | Runner group of the scale set |
| `MAYFLY_MIN_RUNNERS` | `0` | Spare runners that wait for jobs |
| `MAYFLY_MAX_RUNNERS` | `10` | Most runners at one time |
| `MAP_URL` | required | MAP URL, for example `https://map.example.com` |
| `MAP_TOKEN` | required | MAP API token |
| `MAP_PROJECT_ID` | required | Project that the runner sandboxes go in |
| `MAYFLY_RUNNER_TEMPLATE` | required | Path of the runner sandbox template (see below) |
| `MAYFLY_RUNNER_TIMEOUT_MINUTES` | `360` | Minutes after creation (or after the last exec or ingress traffic) after which MAP stops and deletes a runner sandbox |

### Runner template

The runner template is a MAP sandbox spec in YAML, the same as the sandbox
create API takes. mayfly adds `name`, `ACTIONS_RUNNER_INPUT_JITCONFIG` to
`env`, its own `labels`, `autoStopMinutes` and `autoDeleteMinutes` to it.
[`runner/template.yaml`](runner/template.yaml) is a complete example with
Docker.

The GitHub credentials need these permissions:

| Scale set on | Classic token | Fine-grained token or GitHub App |
|---|---|---|
| Repository | `repo` | Repository: *Administration* read and write |
| Organization | `admin:org` | Organization: *Self-hosted runners* read and write |

The MAP API token must be an **admin** of the runner project, because it
creates and deletes sandboxes.

## Deploy on MAP

mayfly runs well as a MAP sandbox itself. Keep the GitHub token and the MAP
API token in MAP credentials. The policy's `envVarKey` sets `GITHUB_TOKEN` and
`MAP_TOKEN` to a placeholder, and the sandbox proxy injects the real tokens at
the network boundary, so the secrets never enter the sandbox. The runner
template goes in as a file.

```yaml
name: mayfly
image: ghcr.io/jakolehm/mayfly:latest
command: mayfly
cpu: 250m
memory: 256Mi
env:
  GITHUB_URL: https://github.com/my-org
  MAYFLY_SCALE_SET_NAME: map
  MAYFLY_RUNNER_TEMPLATE: /etc/mayfly/runner.yaml
  MAP_URL: https://map.example.com
  MAP_PROJECT_ID: <runner project id>
files:
  - path: /etc/mayfly/runner.yaml
    content: |
      # the content of runner/template.yaml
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
        rules:
          - path: /v1/projects/<runner project id>/sandboxes*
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

### Docker in jobs

Container jobs, service containers and `docker build` need a Docker daemon in
the runner sandbox. This works when MAP runs sandboxes on its KVM backend.
The runner image [`ghcr.io/jakolehm/mayfly-runner`](runner/Dockerfile) is the
`actions-runner` image with what is missing for that:

- `start-dockerd`, which the template runs as root before the runner starts.
  The runner itself stays the `runner` user. dockerd gives its socket to the
  `runner` group, because the sandbox does not apply supplementary groups.
- A `runc` wrapper that mounts the sandbox CA bundle into each container, so
  that containers trust the MAP proxy too.
- `iptables`, for the container network.

The template keeps Docker's data on a volume, which is deleted with the
runner.

## Limits

- The JIT config is in the runner sandbox's environment, so the members of the
  runner project can read it. It works for one runner only.
- When mayfly is down, finished runner sandboxes stay until
  `MAYFLY_RUNNER_TIMEOUT_MINUTES` after they were created. A runner sandbox
  that failed without an exit code (state `error`, for example it could not
  start) stays until mayfly deletes it.
- GitHub stops sending jobs to a runner that is more than 30 days older than
  the latest runner release. Rebuild your runner image at least monthly; the
  image workflow here rebuilds `mayfly-runner` every week.
- A job is stopped when its runner sandbox is `MAYFLY_RUNNER_TIMEOUT_MINUTES`
  old, so a job on a spare runner gets less time.

## Development

```sh
mise install
go test -race ./...
```

## License

[MIT](LICENSE)
