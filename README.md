# action-runner-scaler

A Go program that listens to GitHub for waiting jobs and starts one ephemeral runner per job, on Podman containers or on macOS. It uses nothing while no job waits. Each runner gets a unique name and the labels of its size class. The repository is public: it holds no host data.

Podman starts `/home/runner/bin/Runner.Listener run`. The runner reads its JIT configuration from `ACTIONS_RUNNER_INPUT_JITCONFIG`. The container root is writable so the runner can write its JIT files into `/home/runner`.

A host whose configuration has a `macos` object also serves the scale set `<host>-macos`. Each of its runners runs in a VM that tart clones from `macos.image`, boots and deletes once the runner exits. The runner starts over SSH and reads its JIT configuration from standard input. tart and ssh run with `HOME` alone in their environment, since tart keeps its VMs under the home directory. A VM does not keep the Podman machine up, and a pause of the `macos` class repairs nothing. At start, the scaler adopts each VM of the class and counts it busy until tart no longer lists it. An adopted VM that tart lists as stopped holds no runner, as after a restart of the host or a failed removal: the scaler deletes it at once, frees its place and logs `runner.vm.orphan.removed`. An adopted VM that stops later is deleted the same way once two lists in a row show it stopped.

[Architecture](docs/architecture.md): the runtime, the life of a job and the packages.

## Install

Each release carries binaries for `darwin/arm64`, `linux/arm64`, and `linux/amd64`. It also carries a `SHA256SUMS` file and a build provenance attestation for the binaries.

The following command downloads the `linux/arm64` binary and its checksum file. `vX.Y.Z` stands for the release tag.

```sh
gh release download vX.Y.Z --repo arcorbis/action-runner-scaler --pattern 'action-runner-scaler_linux_arm64' --pattern SHA256SUMS
```

A host can download each file with `curl` without `gh` or a credential. `<file>` stands for the binary name or `SHA256SUMS`.

```sh
curl -fsSLO 'https://github.com/arcorbis/action-runner-scaler/releases/download/vX.Y.Z/<file>'
```

The checksum command checks the downloaded binary.

```sh
sha256sum --check --ignore-missing SHA256SUMS
```

macOS uses `shasum` for this check.

```sh
shasum -a 256 --check --ignore-missing SHA256SUMS
```

The attestation command verifies the binary's build provenance.

```sh
gh attestation verify action-runner-scaler_linux_arm64 --repo arcorbis/action-runner-scaler
```

The `version` command prints the release tag.

```sh
chmod +x action-runner-scaler_linux_arm64
./action-runner-scaler_linux_arm64 version
```

## Service

`action-runner-scaler install --config /absolute/path/config.json` writes the current user's launchd agent on macOS or systemd user unit on Linux. The command prints the service manager command for loading the unit; `start` runs it. The `--force` flag replaces an existing unit. On macOS, regenerate and reload an existing agent to apply changes to its property list.

The binary and configuration paths must be absolute. On Linux, these paths cannot contain whitespace, control characters or `%`.

Once loaded, the unit starts the scaler at each login, so a restart of the host needs no manual step:

- On macOS, the launchd agent sets `RunAtLoad` and `KeepAlive`. launchd restarts the scaler whenever it exits, at most once every 30 seconds.
- On Linux, the systemd user unit is wanted by `default.target` and restarts on failure after 30 seconds. A user unit starts at boot, before any login, only when lingering is on for its user (`loginctl enable-linger <user>`). The unit does not set `NoNewPrivileges`: rootless Podman creates its user namespace with `newuidmap`, which needs its setuid bit.

A class whose runners keep exiting before they take a job is paused. An early exit is the exit of a runner that took no job and that the scaler did not stop. After 3 consecutive early exits, the scaler logs `runner.class.paused` at ERROR, starts no runner of that class and leaves its jobs queued on GitHub. On entering the pause, it runs `podman system check --repair` and `podman pull <image>`, and logs each step as `repair.step.done` or `repair.step.failed` without stopping. The first pause lasts 1 minute and each new pause doubles, up to 30 minutes. A runner that takes a job resets the count and the pause length.

A runner that exits before it takes a job, an early exit or an idle stop, stays registered on GitHub, offline. The scaler finds it by name in its scale set, removes it and logs `runner.removed`; a failed removal logs `runner.remove.failed` and the class keeps serving. An adopted runner, and a runner that exits after the scaler was cancelled, is left to GitHub, which removes an ephemeral runner that stays offline for more than a day.

Ansible provisions the service user and the configuration directories. A sync outside the scaler writes the key file that `key_file` names.

## Operate

Each command runs on the host, as the user who owns the service. `<config>` stands for the absolute path of the configuration file.

| Task | Command | Jobs in progress |
|---|---|---|
| Install the service, or replace its unit | `action-runner-scaler install --config <config> [--force]` | Not affected |
| Start the service | `action-runner-scaler start` | None run |
| Restart the service | `action-runner-scaler restart` | Keep running |
| Update to the latest release | `action-runner-scaler update` | Keep running |
| Stop the service and remove its runners | `action-runner-scaler stop --config <config> --force` | Interrupted |
| Remove the runners, service left running | `action-runner-scaler kill-all --config <config> --force` | Interrupted |
| Print the version | `action-runner-scaler version` | Not affected |

### Start

`start` loads the launch agent that `install` wrote (`launchctl bootstrap`) on macOS, and starts the systemd user unit on Linux. A loaded agent is left as it is, and the command prints `already running`. Without an installed unit, the command fails and names `install`.

### Restart

`restart` unloads and loads the launch agent on macOS, and restarts the systemd user unit on Linux. The service must be running; otherwise the command names `start`.

At a restart, the old process closes its message sessions, so it takes no new job. It stops each idle runner once GitHub has removed its registration, and leaves each busy runner running. The new process adopts the runners it finds, counts them against the capacity, even beyond it, and frees their CPUs and memory when each runner exits. A container of the class that does not run (`created`, `exited` or `stopped`) is never adopted: the scaler removes it and logs `runner.dead.removed`. One whose storage record is gone is removed inside the Podman machine, because the remote client refuses it. One that Podman cannot remove stays in place, unadopted, and each start logs `runner.stop.failed` for it. A runner that exits before it takes a job has what is left of its container removed at once. The launch agent sets `AbandonProcessGroup` and the systemd unit sets `KillMode=process`, so the service manager ends only the scaler process. An installed agent without `AbandonProcessGroup` ends the runners and the Podman machine with the scaler; `install --config <config> --force`, then `restart` with no job running, replaces it.

### Stop

`stop --config <config> --force` stops the service, waits until it has exited, then removes the runners of this host: its Podman containers and its Tart clones. Their jobs are interrupted, and GitHub reports them as failed. A container that runs nothing and that Podman cannot remove makes no failure: the command lists it on standard error with the cause, such as `podman rm: exit status 125: container_not_known`, and exits 0 when nothing else failed. A failed removal of any other runner names it with the same cause and exits 1. A stopped Podman machine stays stopped. A service that is already stopped or not installed is no error. `start` serves jobs again.

`kill-all --config <config> --force` removes the same runners and leaves the service running. Base images and other workloads stay in place. `restart` serves jobs again.

### Sleep and wake

The scaler compares the wall clock with the monotonic clock every 30 seconds. A gap above 1 minute is a sleep of the host, and the scaler logs `host.resumed`. It stops each idle runner once GitHub has removed its registration or holds none, and leaves each busy runner running. It reads the clock of the Podman machine: a lag above 30 seconds logs `machine.clock.skewed`, and the machine restarts once no runner is busy (`machine.restarted`). A machine found stopped while runners run logs `machine.lost` and starts again. Fresh runners start after that, and `host.recovered` marks the first one online. No command is needed.

### State and logs

| | macOS | Linux |
|---|---|---|
| State and process ID | `launchctl print gui/$(id -u)/io.github.arcorbis.action-runner-scaler` | `systemctl --user status action-runner-scaler.service` |
| Log | `~/Library/Logs/action-runner-scaler/stderr.log` | `journalctl --user -u action-runner-scaler.service` |

The log holds one JSON object per line ([Logs](#logs)). The following command prints the failures of a log file, one per line:

```sh
jq -c 'select(.severity_number >= 17) | {timestamp, event_name, body, error: .attributes["exception.message"]}' ~/Library/Logs/action-runner-scaler/stderr.log
```

### Update

`action-runner-scaler update [--version vX.Y.Z] [--no-restart]` replaces the running binary with a release of `arcorbis/action-runner-scaler` and restarts the service. Before it installs anything, the command checks that the user can restart the service, with the file of the launch agent or of the systemd unit and the read-only commands `launchctl print gui/<uid>/io.github.arcorbis.action-runner-scaler` (macOS) or `systemctl --user cat action-runner-scaler.service` (Linux), and installs nothing otherwise; root is refused on macOS. Without `--version`, the command installs the latest release. The command prints `already at <tag>` and changes nothing when the binary already is that release. A binary that does not carry a release tag, such as a development build, always updates.

The command checks the release before it installs it:

- The binary matches its line in the `SHA256SUMS` asset of the release.
- The binary has a GitHub build provenance attestation that verifies against the Sigstore public-good trusted root. The attestation names the `release.yml` workflow of `arcorbis/action-runner-scaler` on `main` and the SLSA provenance predicate. The trusted root is fetched with TUF and cached under the user cache directory.

A failed check installs nothing. The command writes the new binary next to the old one and renames it over the old one, so the old binary stays in place on any failure. The `--no-restart` flag skips the restart. The restart runs `launchctl bootout gui/<uid>/io.github.arcorbis.action-runner-scaler`, then `launchctl bootstrap gui/<uid> ~/Library/LaunchAgents/io.github.arcorbis.action-runner-scaler.plist` on macOS, and `systemctl --user restart action-runner-scaler.service` on Linux. On macOS the restart unloads and loads the launch agent again, because launchd keeps the code requirement of the binary it loaded and refuses a replaced binary on `kickstart`.

A host without network access to the GitHub API installs the release binary over the old one by hand and runs the restart command above.

## Configuration

One JSON file describes a host. It holds identifiers and paths, never a secret. An unknown field is refused and each error names its field. Durations use Go syntax (`30s`, `10m`). Every path is absolute.

```json
{
  "organization_url": "https://github.com/example-org",
  "runner_group": "default",
  "host": "lab-1",
  "architecture": "ARM64",
  "image": "registry.example.test/example-org/runner:1.2.3@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "capacity": {"cpus": 8, "memory_gib": 16},
  "classes": ["xsmall", "xsmall-hm", "small", "medium", "large"],
  "github_app": {"client_id": "Iv1.0123456789abcdef", "installation_id": 4242},
  "key_file": "/var/lib/example/app-key.pem",
  "podman": {
    "path": "/opt/example/bin/podman",
    "environment": ["PATH=/usr/bin:/bin", "HOME=/home/runner"],
    "machine": "example-machine",
    "machine_idle_delay": "10m"
  },
  "runner_idle_delay": "30s",
  "log_level": "INFO",
  "metrics": {"listen": "127.0.0.1:9464"},
  "macos": {
    "max_runners": 2,
    "tart_path": "/opt/example/bin/tart",
    "ssh_path": "/usr/bin/ssh",
    "ssh_key_path": "/etc/example/runner-key",
    "image": "example-runner-macos",
    "guest_user": "runner",
    "boot_timeout": "3m",
    "image_keeper": {
      "xcode_path": "/Applications/Xcode.app",
      "recipe_repository": "example-org/example-infra",
      "recipe_path": "images/macos/recipe.json"
    }
  }
}
```

| Field | Rule |
|---|---|
| `organization_url` | `https://github.com/<organization>` |
| `host` | lowercase letters, digits and inner dashes; short enough for a runner name |
| `architecture` | `ARM64` or `X64` |
| `image` | `<registry>/<path>:<tag>@sha256:<64 lowercase hex>`, a tag other than `latest`; the digest comes from the release notes of `action-runners` |
| `capacity.cpus` | the CPUs that the Podman runners take together, at least 1 |
| `capacity.memory_gib` | the GiB of memory that the Podman runners take together, at least 1 |
| `classes` | the list of the Podman classes the host serves, each once; they share `capacity`. A class whose single runner does not fit in `capacity` is refused, and so is `macos`. A map of class to maximum is refused. |
| `class_groups` | optional; a map of class to runner group, for the classes that do not use `runner_group`. The class `e2e` must have an entry, other than `default` and `runner_group`. A class that `classes` does not list is refused. |
| `key_file` | the file that holds the private key of the GitHub App in PEM form; a sync outside the scaler writes it. The file gives nothing to group or others and holds at most 16384 bytes. The scaler reads it again each time it asks GitHub for a new installation token, so a rotated key needs no restart. A bad file after a good read keeps the last good key and writes one `key.file.read.failed` warning per streak of failures. Required. |
| `podman.environment` | `NAME=value` entries, the base environment of every podman process |
| `podman.machine` | optional; when set, `podman.machine_idle_delay` is required, and every podman process uses the connection of this machine, whatever the default connection of the user is, unless `podman.environment` sets `CONTAINER_CONNECTION` or `CONTAINER_HOST` |
| `macos` | optional; when set, the host also serves the `macos` class and every field below is required, `image_keeper` excepted |
| `macos.max_runners` | 1 or 2, the number of macOS VMs that Apple's licence allows at once on one Mac |
| `macos.image` | the name of a local tart VM, cloned for each runner: letters, digits, `.`, `_` and `-` |
| `macos.guest_user` | the macOS short user name that SSH logs in as |
| `macos.ssh_key_path` | the private key that SSH presents to the VM |
| `macos.boot_timeout` | whole seconds from `30s` to `10m`, the wait for the address of a booting VM |
| `macos.image_keeper` | optional; when set, the scaler builds `macos.image` itself ([macOS image](#macos-image)), and every field of the object is required |
| `macos.image_keeper.xcode_path` | the Xcode application of the host that the image copies |
| `macos.image_keeper.recipe_repository` | `<owner>/<name>` of the repository that holds the recipe |
| `macos.image_keeper.recipe_path` | the recipe file on the default branch of that repository |
| `log_level` | optional; `DEBUG`, `INFO`, `WARN` or `ERROR`, the lowest level written; `INFO` when absent |
| `metrics` | optional; when absent, no metrics endpoint runs |
| `metrics.listen` | `<host>:<port>` of the metrics endpoint, a port from 1 to 65535; an error names the field, never its value |

Each runner container has these limits. The work directory and `/tmp` live on the container disk and go away with the container. `/dev/shm` counts against the memory limit.

| Class | CPUs | Memory | Shared memory |
|---|---|---|---|
| `xsmall` | 1 | 2 GiB | 256 MiB |
| `xsmall-hm` | 1 | 4 GiB | 256 MiB |
| `small` | 2 | 4 GiB | 512 MiB |
| `small-hm` | 2 | 6 GiB | 512 MiB |
| `medium` | 3 | 6 GiB | 1 GiB |
| `medium-hm` | 3 | 8 GiB | 1 GiB |
| `large` | 4 | 8 GiB | 2 GiB |
| `large-hm` | 4 | 12 GiB | 2 GiB |
| `xlarge` | 6 | 12 GiB | 2 GiB |
| `image` | 2 | 4 GiB | 512 MiB |
| `e2e` | 3 | 6 GiB | 1 GiB |

The size of a class gives its CPUs. A class has 2 GiB of memory per CPU. The suffix `-hm` doubles the memory of its size, up to the memory of the next size: no job measured on the hosts uses more.

### Image builds

A job of the class `image` builds container images with the rootless Podman of the runner image: `podman build`, then `podman push`. Only the class `e2e` can build one too.

| The container of the class | Reason |
|---|---|
| Has the capabilities `SETUID`, `SETGID` and `SYS_CHROOT` | Podman maps the users of the image and enters its files. |
| Maps no user of the host (`--userns nomap`) | A job can become the root user of its container. |
| Keeps the images in an anonymous volume, removed with the container | The layers of an image need a file system of the host. |

`no-new-privileges` and the default seccomp profile stay, and the container reaches no engine socket. Each job starts with an empty storage, so it pulls its base images. A build step runs in a chroot (`BUILDAH_ISOLATION`). `podman run` is not supported in a job: read an image with `podman image inspect`.

The class needs the runner image of the same release or later.

### Containers in a job

A job of the class `e2e` also starts containers with `podman run`: a database, an application, a private network between them and ports published on the runner. The containers, their images and their volumes go away with the runner. The class has what the class `image` has, and two more things.

| The container of the class `e2e` | Reason |
|---|---|
| Sees the whole `/proc` (`--security-opt unmask=/proc/*`) | The kernel lets a container mount its own `/proc` only where the outer one hides nothing. |
| Has the device `/dev/net/tun` | A network between containers needs it. |

The kernel of the host stays closed: no user of the host is mapped in the runner container, so its root user can neither write a kernel setting nor read the kernel memory. The CI of this repository checks it. A `--privileged` container does not start, and a container has no control group, so only the runner limits its memory and its CPUs.

These jobs run whole applications, so the class has a runner group of its own, set in `class_groups`. On GitHub, that group gives the class to the chosen repositories only. The scaler refuses to start when the group is absent, or is `default` or `runner_group`. A class that moves to another group gets a new scale set in the new group: the old one stays on GitHub until it is deleted there.

### Capacity and placement

`capacity` is the budget of CPUs and memory that the runners of the listed classes share. It leaves room for the host itself: on a Mac, it is part of the Podman machine. A class whose single runner does not fit in `capacity` is refused. Two examples:

| Host | `capacity` | Runners that fit at once, for example |
|---|---|---|
| Mac | `{"cpus": 6, "memory_gib": 9}` | 4 `xsmall`; 1 `small` and 2 `xsmall`; 1 `medium` and 1 `xsmall` |
| Lab CI VM | `{"cpus": 8, "memory_gib": 16}` | 8 `xsmall`; 2 `large`; 1 `xlarge` and 1 `small` |

Each scale set has a maximum of the runners of its class that `capacity` holds alone. The classes have no maximum of their own: they take from the same budget.

At each poll, a container class announces to GitHub its running runners plus those that still fit in the budget left. A change of the room ends the poll after one second, and the next poll announces the new number. Two hosts can thus serve the same class: a job goes to the host with room. A full host announces no place, except one for 5 seconds each minute: a job that no other host takes then joins its queue, where its wait counts. Jobs that arrive in the same second can still go to the same host. The `macos` class always announces `macos.max_runners`.

At each request for a runner, the scaler chooses the waiting jobs to start now. It looks at the jobs that wait in every listed class and at the budget left, and picks the set of jobs that fits with the highest total value: an exact two-dimensional knapsack over CPUs and GiB. The value of a job is `(job CPUs / capacity CPUs + job GiB / capacity GiB) × (1 + wait / 2 minutes)`. The value follows the size of a job, so the choice does not favour small jobs, and it grows with the wait. A runner of a class starts only when the chosen set holds a job of that class.

A job that never fits could wait forever behind smaller ones. Once the oldest waiting job has waited more than 5 minutes, the scaler starts no runner of another class until that job starts, and logs `capacity.reserved`. The budget then frees up as runners exit.

The scaler sees the number of jobs that wait in each class, not the jobs themselves. It stamps each new waiting job when the count of its class rises, and removes the oldest stamp when the count falls or a runner starts. The wait of a job is the age of its stamp.

A runner exit frees its CPUs and memory and makes every class try again at once, without a message from its scale set. A runner that held a job and exits lowers the count of its class until the next message, so its finished job starts no runner. A paused class counts no waiting job and holds back no other class. The `macos` class stays outside the budget: `macos.max_runners` limits its VMs.

### Labels

Every runner has four labels: `self-hosted`, its system, its architecture and its size. A runner of a size class has `self-hosted`, `Linux`, the architecture and `<class>`. A runner of the `macos` class runs in a macOS VM and has `self-hosted`, `macOS`, the architecture and `medium`. A job asks for `self-hosted`, the size and the system it needs, for example `runs-on: [self-hosted, Linux, xsmall-hm]`; GitHub compares labels without regard to case. A host serves only the classes its configuration lists.

### Upgrade to 3.0.0

Release 3.0.0 replaces the map of class to maximum with `capacity` and a list of classes. A file with the map form fails to load, and the error names the change.

| Before 3.0.0 | From 3.0.0 |
|---|---|
| `"classes": {"small": 4, "medium": 2, "large": 1}` | `"capacity": {"cpus": 8, "memory_gib": 16}, "classes": ["xsmall", "xsmall-hm", "small", "medium", "large"]` |

`small`, `medium` and `large` keep their labels, so the jobs that ask for them keep a runner. `small` becomes 2 CPUs and 4 GiB, `medium` 3 CPUs and 6 GiB, and `large` stays 4 CPUs and 8 GiB. The order of the upgrade:

1. Update each host and its configuration. Keep `small`, `medium` and `large` in `classes`, and add `xsmall` and `xsmall-hm`.
2. Once the hosts serve the new classes, move the light jobs of the other repositories to `xsmall`, and semgrep to `xsmall-hm`.

## macOS image

With `macos.image_keeper`, the scaler rebuilds `macos.image` when one of its inputs changes. Without it, the image stays as it is.

The inputs are the version and build number of the Xcode of the host, and the recipe on the default branch of `recipe_repository`, so a merge there approves a change. The recipe is a JSON file with these three fields and no other:

```json
{
  "base_image": "registry.example.test/example-org/macos-base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "runner_version": "v2.339.1",
  "runner_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
}
```

`base_image` can also hold a tag before the digest. The GitHub App needs read access to the contents of the recipe repository.

The scaler compares the inputs with the image in service at start, then every 6 hours. A build starts once no runner of any class was busy for 10 minutes and 80 GB of disk are free. It takes these steps:

1. Clone the base image into `<image>-candidate`, grow its disk to 100 GB and give it half the CPUs of the host.
2. Copy Xcode into it, accept the Xcode licence, download the iOS platform, install the runner and the public key of `macos.ssh_key_path`.
3. Boot a clone, `<image>-verify`, run `swift test` on a new package over SSH and boot an iPhone simulator.
4. Rename the candidate to `macos.image` and delete the old image. No runner clones the image meanwhile.

With `macos.max_runners` set to 2, a build takes one of the two places, since a host runs two macOS VMs at most. A failed build deletes its VMs and keeps the image. After 3 failed builds of the same inputs, no build starts until an input changes. A build that a sleep or a stop of the scaler cut is not counted. A build ends after 3 hours at most.

`~/.local/state/action-runner-scaler/macos-image.json` holds the inputs of the image in service, and the count and the error of the last failed build. Removing the file makes the next check build again. The log events are `image.check`, `image.build.started`, `image.build.succeeded`, `image.build.failed`, `image.build.skipped` (`busy`, `disk` or `failures`) and `image.swapped`.

## Logs

The `run` command writes one JSON object per line to standard error, in the OpenTelemetry log data model of the [`logging` skill](https://github.com/arcorbis/claude-plugins/blob/develop/plugins/arcorbis-observability/skills/logging/SKILL.md) of `arcorbis-observability`:

- `timestamp`: RFC 3339 in UTC with nanoseconds.
- `severity_text` and `severity_number`: `DEBUG` 5, `INFO` 9, `WARN` 13, `ERROR` 17, `FATAL` 21. Lines below the `log_level` of the configuration, `INFO` by default, are not written.
- `body`: a fixed sentence.
- `event_name`: the dotted name of the event, when the line has one. Every line of the `actions/scaleset` listener has `listener.message`, and its attributes start with `listener.`. The listener's line before each poll, `Getting next message`, is written at `DEBUG`.
- `resource`: `service.name` `action-runner-scaler`, `service.version`, `service.instance.id` drawn at start, `deployment.environment.name` `ci`, and `process.pid`. `OTEL_RESOURCE_ATTRIBUTES` (comma-separated `key=value` pairs, percent-encoded) overrides or adds keys, and `OTEL_SERVICE_NAME` overrides `service.name`. A malformed `OTEL_RESOURCE_ATTRIBUTES` stops `run` before any call to GitHub.
- `attributes`: the variable data, a group as a dotted prefix. A line at `WARN` and above also carries `code.function.name`, `code.file.path` (relative to the repository root, or `module@version/...` for a library) and `code.line.number`.

A failure carries `error.type` and `exception.type`, the Go type of its root cause: the innermost error of its `Unwrap` chain, through the first member of each `errors.Join` (`*exec.ExitError`, `syscall.Errno`). `exception.message` holds the safe parts of the chain, outermost first, joined by `: `; the members of a join are joined by `; `. A safe part is the message of a type that implements `logging.SafeError`, or a fixed description of a well-known error: the process state of an `*exec.ExitError` (`exit status 125`, `signal: killed`), the text of a `syscall.Errno` (`connection refused`), the operation of an `*fs.PathError`, `*os.SyscallError`, `*net.OpError` or `*url.Error`, and the text of `context.Canceled`, `context.DeadlineExceeded`, `exec.ErrNotFound` (`executable not found`), `io.EOF`, `io.ErrUnexpectedEOF`, `fs.ErrNotExist` and `fs.ErrPermission`. No other error text is written, so no name, path, address or URL reaches the log. A chain without a safe part has no `exception.message`. A failed `podman` or `tart` command is a `logging.CommandError`: its part names the program and its subcommand words, never their arguments, and the classified cause of its error output (`connection_refused`, `clock_skew`, `network`, `registration_expired`, `machine_stopped`, `container_not_known`, `user_namespace`) follows the exit status; an unknown cause is left out. An outage of the Podman machine reads `podman ps: exit status 125: connection_refused`. `exception.stacktrace` has one line per type of the chain, outermost first, each with its safe part, each member of an `errors.Join` with its own indented chain. A trace above 256 KiB keeps its first and last lines and replaces the lines between with `[… N frames omitted …]`. A panic writes the stack of its goroutine, with the argument words of each function line removed. The other commands write their error as one line of plain text.

A field without a value is left out. A runner is named by `runner.id`, the random suffix of its name, and `runner.class`: the full runner name and the `host` label appear in no line. Durations are seconds, as numbers.

```json
{"timestamp":"2026-12-10T08:14:03.123456789Z","severity_text":"ERROR","body":"repair step failed","severity_number":17,"event_name":"repair.step.failed","resource":{"service.name":"action-runner-scaler","service.version":"v1.1.0","service.instance.id":"6f1c2a9e0b7d4c3a8e5f1d2c3b4a5968","deployment.environment.name":"ci","process.pid":4242},"attributes":{"runner.class":"small","runner.repair.step":"system_check","error.type":"*exec.ExitError","exception.type":"*exec.ExitError","exception.message":"podman system check: exit status 125: connection_refused","exception.stacktrace":"*logging.CommandError: podman system check: connection_refused\n*exec.ExitError: exit status 125","code.function.name":"github.com/arcorbis/action-runner-scaler/internal/podman.(*Runtime).Repair","code.file.path":"internal/podman/repair.go","code.line.number":26}}
```

| Event | Level | Attributes |
|---|---|---|
| `scaler.started` | INFO | `runner.class.count` |
| `scaler.stopped` | INFO | none; written when a cancel stopped every class |
| `scaler.failed` | FATAL | `error.type`, `exception.*`; written when `run` returns an error, before the exit with code 1 |
| `scaler.panicked` | FATAL | `exception.type`, `exception.stacktrace`; written on a panic in a goroutine of the scaler, before the exit with code 2 |
| `metrics.serving` | INFO | none; written when the metrics endpoint listens |
| `scaleset.serving` | INFO | `runner.class`, `runner.scale_set.id`, `runner.scale_set.labels` (comma-separated, as GitHub holds them), `runner.scale_set.max_runners` |
| `scaleset.replaced` | WARN | `runner.class`, `runner.scale_set.id`, `runner.scale_set.labels`, `runner.scale_set.replaced_labels`; written when an update left the old labels of a scale set ([actions/scaleset#140](https://github.com/actions/scaleset/issues/140)) and the scale set was deleted and created again |
| `job.assigned` | INFO | `runner.class`, `vcs.repository.name`, `cicd.pipeline.name` (the workflow file), `cicd.pipeline.run.id`, `cicd.pipeline.task.name` (the job), `cicd.pipeline.task.run.id` (the job ID of the message) |
| `job.started` | INFO | the attributes of `job.assigned`, `runner.id`, `job.queue.duration` (from the queueing to the runner) |
| `job.completed` | INFO; WARN when the result is not `success` | the attributes of `job.assigned`, `cicd.pipeline.task.run.result` (`success`, `failure`, `cancellation`), `runner.id` and `job.duration` once a runner took the job |
| `session.close.failed` | ERROR | `runner.class`, `error.type`, `exception.*` |
| `listener.message` | as the library writes it | `runner.class`, `runner.scale_set.id`, and the library's attributes, under `listener.` |
| `runner.started` | INFO | `runner.id`, `runner.class` |
| `runner.online` | INFO after GitHub accepts the runner session | `runner.id`, `runner.class`, `runner.online.duration` |
| `runner.offline` | WARN after two minutes without an accepted session | `runner.id`, `runner.class`, `runner.offline.duration` |
| `runner.adopted` | INFO | `runner.id`, `runner.class` |
| `runner.dead.removed` | WARN | `runner.id`, `runner.class`; written when a container of the class that does not run was removed instead of adopted |
| `runner.dead.list.failed` | WARN | `runner.class`, `error.type`, `exception.*`; the adoption goes on |
| `runner.container.exited` | INFO; WARN when the code is not 0 | `runner.id`, `process.exit.code`, `runner.exit.cause` on WARN |
| `runner.container.resources` | INFO | `runner.id`, `runner.class`, sample count and duration, memory minimum, peak, mean and limit in bytes, working set peak and mean in bytes (`runner.container.memory.working_set.peak`, `runner.container.memory.working_set.mean`), observed OOM kills, CPU time and throttled time in seconds, and minimum, maximum and mean CPU usage in cores |
| `runner.vm.exited` | INFO; WARN when the code is not 0 | `runner.id`, `process.exit.code` of the SSH session, `runner.exit.cause` on WARN |
| `runner.vm.orphan.removed` | WARN | `runner.id`; written when an adopted VM that tart lists as stopped was deleted |
| `runner.vm.remove.failed` | ERROR | `runner.id`, `error.type`, `exception.*` |
| `runner.exited` | INFO | `runner.id`, `runner.class`, `runner.duration`, `runner.busy` |
| `runner.stopped` | INFO | `runner.id`, `runner.class`, `runner.stop.reason` (`idle`, `handover`, `surplus`, `host_resumed`), `runner.idle.duration` (idle only) |
| `runner.stop.failed` | ERROR | `runner.id`, `runner.class`, `error.type`, `exception.*` |
| `runner.removed` | INFO | `runner.id`, `runner.class`; written when GitHub accepts deregistration |
| `runner.remove.failed` | ERROR | `runner.id`, `runner.class`, `error.type`, `exception.*` |
| `runner.class.paused` | ERROR | `runner.id`, `runner.class`, `runner.early_exits`, `runner.pause.duration` |
| `repair.step.done` | INFO | `runner.class`, `runner.repair.step` (`system_check`, `pull`) |
| `repair.step.failed` | ERROR | `runner.class`, `runner.repair.step`, `error.type`, `exception.*` |
| `host.recovered` | INFO | `host.recovery.duration` |
| `host.resumed` | WARN | `host.sleep.duration` |
| `host.recovery.failed` | ERROR | error attributes |
| `machine.clock.skewed` | WARN | `runner.machine.clock.skew` |
| `machine.restarted` | INFO | none |
| `machine.lost` | WARN | `runner.machine.name`, `runner.busy.count` |
| `machine.leftover.stopped` | WARN | `runner.machine.name`, `process.pid`; written when a `gvproxy` that an earlier start of the machine left behind was stopped before a start |
| `machine.leftover.stop.failed` | ERROR | `runner.machine.name`, `error.type`, `exception.*`; the start goes on |
| `machine.started` | INFO | `runner.machine.name` |
| `machine.kept` | INFO | `runner.machine.name` |
| `machine.stopped` | INFO | `runner.machine.name` |
| `machine.list.failed` | ERROR | `runner.machine.name`, `error.type`, `exception.*` |
| `machine.stop.failed` | ERROR | `runner.machine.name`, `error.type`, `exception.*` |
| `capacity.decided` | DEBUG | `runner.class`, `runner.capacity.granted`, `runner.capacity.reason` (`planned`, `not_planned`, `no_room`, `reserved`), `runner.capacity.cpus.free`, `runner.capacity.memory.free` (bytes); written at each request for a runner of a container class |
| `capacity.reserved` | WARN | `runner.class`, `runner.capacity.wait.duration`; written when the oldest waiting job has waited more than 5 minutes and the budget is kept for its class |
| `key.file.read.failed` | WARN | `error.type`, `exception.*`; written once per streak of failed reads of `key_file`, when the scaler signs with the last good key |

A skewed machine is restarted after its runners exit. Other containers keep the machine running. Podman recovery retries every 30 seconds while other containers are running.

## Observability

### Loki

The log lines follow the [line format](#logs). A collector reads them and places their fields in Loki as follows.

| Loki place | Fields |
|---|---|
| Stream labels | `service_name` (from `resource.service.name`), `service_namespace` (when set), `deployment_environment`, `host` (added by the collector), `level` (from `severity_text`) |
| Structured metadata | `event_name`, `trace_id`, `span_id`, `runner.class`, `runner.id`, `cicd.pipeline.run.id`, `cicd.pipeline.task.run.id` |
| Line body | the whole JSON line; the other attributes are read with `\| json` |
| Timestamp | the `timestamp` field |

The scaler writes no host name and no address. `cicd.pipeline.task.run.id` joins the `job.assigned`, `job.started` and `job.completed` lines of one job.

### Metrics

With a `metrics` object, `run` serves `GET /metrics` in the Prometheus text format on `metrics.listen`, and writes `metrics.serving` once it listens. A failure to listen stops `run` before any call to GitHub; its error names neither the address nor the port. The endpoint stops with `run`. The registry also holds the `go_*` and `process_*` metrics of the Go client.

| Metric | Type | Labels |
|---|---|---|
| `cicd_worker_count` | gauge, read at the scrape | `runner_class`, `cicd_worker_state` (`available`, `busy`) |
| `runner_scaler_max_runners` | gauge, the runners of the class that the capacity holds alone, or `macos.max_runners` | `runner_class` |
| `runner_scaler_class_paused` | gauge, 1 while the class is paused after early exits, 0 otherwise | `runner_class` |
| `runner_scaler_job_queue_duration_seconds` | histogram, buckets 1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600 | `runner_class`, `vcs_repository_name` |
| `runner_scaler_job_duration_seconds` | histogram, buckets 10, 30, 60, 120, 300, 600, 1200, 1800, 3600, 7200 | `runner_class`, `vcs_repository_name`, `cicd_pipeline_task_run_result` |
| `runner_scaler_runner_exits_total` | counter | `runner_class`, `reason` (`job`, `idle`, `surplus`, `early`, `shutdown`) |
| `runner_scaler_runner_nonzero_exits_total` | counter, a container or VM that exited with a code other than 0 | `runner_class` |
| `runner_scaler_container_memory_bytes` | histogram, one observation of each available statistic per sampled container | `runner_class`, `statistic` (`minimum`, `mean`, `peak`, `working_set_mean`, `working_set_peak`) |
| `runner_scaler_container_cpu_cores` | histogram, one observation of each statistic per container with two or more samples | `runner_class`, `statistic` (`minimum`, `mean`, `maximum`) |
| `runner_scaler_container_oom_kills_total` | counter, OOM kills observed in sampled cgroups | `runner_class` |
| `runner_scaler_listener_last_message_timestamp_seconds` | gauge, the Unix time of the last answer to a poll | `runner_class` |
| `cicd_system_errors_total` | counter | `cicd_system_component` (`listener`, `registration`, `podman`, `tart`), `error_type` (the `error.type` of the log line) |
| `runner_scaler_build_info` | gauge, always 1 | `version` |

A job without a known duration adds no observation to its histogram. The reason of a runner exit is `job` when the runner held a job, `idle` when the scaler stopped an idle runner, `surplus` when it retired an idle runner that no job waits for or that the capacity does not hold, `shutdown` when `run` ended, and `early` otherwise. No label holds a runner name or ID, a run or job ID, a job or workflow name, a branch, a host name or an address.

In a container, `metrics.listen` is `0.0.0.0:<port>`, and the port is published on `127.0.0.1` of the host only.

The scaler samples newly started Linux containers every five seconds. It reports the sampled memory minimum and a time-weighted estimate of mean memory. The kernel supplies the memory high water mark at the last sample. CPU usage is the change in cgroup CPU time divided by elapsed wall time. CPU minimum and maximum are interval rates, and mean CPU usage covers the measured window. CPU rates and mean memory require at least two samples. The scaler can report earlier samples after a container dies, but a kill after the final sample can escape observation. The runner completion log reads the final cgroup counters when the runner survives.

Alloy can scrape the scaler's `/metrics` endpoint with [`prometheus.scrape`](https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.scrape/) and forward those series to a Prometheus-compatible receiver. Feed the scaler's JSON log to [`loki.process`](https://grafana.com/docs/alloy/latest/reference/components/loki/loki.process/) using the Loki fields above. Store the event name as `event_name` and `attributes["runner.id"]` as `runner_id` in structured metadata. The runner ID correlates the resource event with `job.completed` and stays out of Prometheus labels and Loki stream labels.

The minimum, mean and peak of the memory count the page cache of the container, which the kernel reclaims before it kills a process. The working set leaves out the inactive file cache of `memory.stat`, so it shows the memory a job needs. The scaler reads it every 5 seconds, so its peak can miss a spike shorter than that. A container whose `memory.stat` has no `inactive_file` has no working set.

A Grafana panel can query the 95th percentile of peak RAM by runner class using `histogram_quantile(0.95, sum by (le, runner_class) (rate(runner_scaler_container_memory_bytes_bucket{statistic="peak"}[1h])))`. For an individual runner, select `{service_name="action-runner-scaler"} | event_name="runner.container.resources" | runner_id="<id>"` in Loki. The JSON attributes contain that runner's minimum, peak and mean values and the duration covered by the samples.

## Runner image

The `runner-image` directory builds the Linux runner image. It includes Node in the runner tool cache, GitHub CLI, jq, yq and Chromium system libraries. Jobs install other toolchains as needed. CI builds and tests both Linux architectures on GitHub-hosted runners.

The image reports the container's peak memory, memory limit, memory events and CPU statistics in the GitHub Actions `Complete runner` log. The report requires the runner process to survive until job completion.

A published release builds and tests both architectures and publishes `ghcr.io/arcorbis/action-runner-scaler/runner:<version>`. The release notes record the manifest digest. Hosts can continue using an existing pinned image until they explicitly update their configuration.
