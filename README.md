# action-runner-scaler

A Go program that listens to GitHub for waiting jobs and starts one ephemeral runner per job, on Podman containers or on macOS. It uses nothing while no job waits. Each runner gets a unique name and the labels of its size class. The repository is public: it holds no host data.

## Configuration

One JSON file describes a host. It holds identifiers and paths, never a secret. An unknown field is refused and each error names its field. Durations use Go syntax (`30s`, `10m`). Every path is absolute.

```json
{
  "organization_url": "https://github.com/example-org",
  "runner_group": "default",
  "host": "lab-1",
  "architecture": "ARM64",
  "image": "registry.example.test/example-org/runner:1.2.3@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "classes": {"small": 4, "medium": 2, "large": 1},
  "github_app": {"client_id": "Iv1.0123456789abcdef", "installation_id": 4242},
  "bitwarden": {
    "secret_id": "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d",
    "bws_path": "/opt/example/bin/bws"
  },
  "bootstrap_token_path": "/etc/example/bootstrap-token",
  "podman": {
    "path": "/opt/example/bin/podman",
    "environment": ["PATH=/usr/bin:/bin", "HOME=/home/runner"],
    "machine": "example-machine",
    "machine_idle_delay": "10m"
  },
  "runner_idle_delay": "30s"
}
```

| Field | Rule |
|---|---|
| `organization_url` | `https://github.com/<organization>` |
| `host` | lowercase letters, digits and inner dashes; short enough for a runner name |
| `architecture` | `ARM64` or `X64` |
| `image` | `<registry>/<path>:<tag>@sha256:<64 lowercase hex>`, a tag other than `latest`; the digest comes from the release notes of `action-runners` |
| `classes` | size class (`small`, `medium`, `large`) to a maximum of at least 1 |
| `bitwarden.secret_id` | a UUID |
| `podman.environment` | `NAME=value` entries, the base environment of every podman process |
| `podman.machine` | optional; when set, `podman.machine_idle_delay` is required |
