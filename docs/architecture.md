# Architecture

`action-runner-scaler` is one Go binary. `run` serves one scale set per size class of a host, and starts one ephemeral runner per job that GitHub assigns to it. The container classes of a host share one budget of CPUs and memory.

## Runtime

```mermaid
flowchart LR
  subgraph host["Host"]
    scaler["action-runner-scaler run"]
    keyfile["App key file"]
    config["Configuration file"]
    podman["Podman<br/>machine and containers<br/>xsmall to xlarge, image, e2e"]
    tart["tart<br/>macOS VMs<br/>macos"]
    collector["Metrics collector"]
  end

  subgraph platforms["Platforms"]
    github[("GitHub<br/>organization scale sets")]
    registry[("Image registry")]
  end

  config --> scaler
  keyfile -- "App private key" --> scaler
  scaler -- "App token, scale sets,<br/>message sessions" --> github
  github -- "jobs assigned" --> scaler
  scaler -- "JIT configuration" --> podman
  scaler -- "JIT configuration over SSH" --> tart
  podman -- "pulls the pinned image" --> registry
  podman -- "runner takes one job" --> github
  tart -- "runner takes one job" --> github
  collector -- "GET /metrics" --> scaler

  classDef infraNode fill:#FFE9DB,stroke:#FF6B1A,color:#14233D
  classDef platformNode fill:#E3E8F1,stroke:#14233D,color:#14233D
  classDef fileNode fill:#F8EDD3,stroke:#B98A3C,color:#14233D
  class scaler,podman,tart,collector infraNode
  class config,keyfile fileNode
  class github,registry platformNode
  style host fill:#FF6B1A1A,stroke:#FF6B1A
  style platforms fill:#14233D1A,stroke:#14233D
```

- The configuration file holds identifiers and paths. `key_file` names the file that holds the private key of the GitHub App. The scaler reads the file again each time it asks GitHub for a new installation token. A bad file after a good read keeps the last good key and logs one warning.
- Each class has its own scale set, named after the host and the class, and its own listener goroutine. An error in one class stops every class.
- The container classes take their runners from one allocator, which holds the `capacity` of the configuration. Each poll announces to GitHub the room that the allocator has left for the class. The `macos` class has a pool of `macos.max_runners` places of its own.
- With a `metrics` object in the configuration, `run` serves Prometheus metrics on the address it names. A collector on the same host scrapes them.
- With a `macos.image_keeper` object, one more goroutine keeps the macOS image. It reads a recipe on the default branch of a repository through the GitHub App, builds a candidate VM with tart, verifies a clone over SSH and renames the candidate to the image name. A lock in the tart runtime keeps a runner clone and the rename apart. While it builds, the keeper holds one of the two places of the `macos` class.

## A job, from waiting to done

```mermaid
sequenceDiagram
  box rgba(20,35,61,0.10) GitHub
    participant github as Scale set
  end
  box rgba(255,107,26,0.12) action-runner-scaler
    participant listener as Listener
    participant scaler as Scaler
    participant allocator as Allocator
  end
  box rgba(255,107,26,0.06) Host
    participant runtime as Podman or tart
  end

  github->>listener: message: jobs assigned and started
  listener->>scaler: Scale(message)
  scaler->>github: acquire the jobs
  scaler->>scaler: mark busy, stop surplus idle runners
  scaler->>allocator: report the waiting jobs, ask for a runner of the class
  scaler->>github: JIT configuration for a unique name
  scaler->>runtime: start one runner
  runtime->>github: the runner takes one job, then exits
  runtime-->>scaler: exited
  scaler->>allocator: free its CPUs and memory
  allocator-->>scaler: wake every class
  scaler->>github: remove the registration if no job was taken
```

- A runner that exits without a job, when the scaler did not stop it, counts as an early exit. Three early exits pause the class and repair the runtime. The pause doubles at each new pause, up to 30 minutes.
- The allocator grants a runner when the best set of waiting jobs that fits in the free budget holds a job of the class: a two-dimensional knapsack whose value grows with the size and the wait of each job. Once the oldest job has waited 5 minutes, only its class may start a runner.
- A release, a grant or a change of demand wakes every container class, so a job of one class starts as soon as another class frees the budget.
- At start, the scaler adopts the containers of its class left by a previous run and stops their surplus.

## Packages

```mermaid
flowchart TB
  main["main"] --> cli
  cli --> config
  cli --> credentials
  cli --> github
  cli --> scaler
  cli --> podman
  cli --> tart
  cli --> service
  cli --> logging
  cli --> runner
  cli --> metrics
  cli --> macimage
  macimage --> tart
  macimage --> logging
  config --> credentials
  config --> runner
  github --> scaler
  github --> runner
  podman --> scaler
  podman --> runner
  podman --> logging
  tart --> runner
  tart --> logging
  scaler --> runner
  scaler --> logging
  metrics --> runner
  metrics --> logging
  runner --> logging

  classDef entryNode fill:#F8EDD3,stroke:#B98A3C,color:#14233D
  classDef coreNode fill:#FFE9DB,stroke:#FF6B1A,color:#14233D
  classDef edgeNode fill:#E3E8F1,stroke:#14233D,color:#14233D
  class main,cli entryNode
  class scaler,runner,config,logging,macimage coreNode
  class github,podman,tart,credentials,service,metrics edgeNode
```

| Package | Role |
|---|---|
| `cli` | Commands `run`, `install`, `start`, `restart`, `update`, `stop`, `kill-all` and `version` |
| `config` | The configuration file of a host |
| `credentials` | The App key from a file, and the JWT of the App signed with it |
| `github` | Client, scale sets, message sessions, listeners, runner registrations and a file of a repository |
| `scaler` | One runner per assigned job, idle stop, early-exit pause |
| `runner` | Size classes, unique names, the allocator of the shared CPUs and memory, the pool of macOS places and the runtime interface |
| `podman` | Runner containers and the Podman machine |
| `tart` | Disposable macOS VMs, and the build, verification and swap of their image |
| `macimage` | When the macOS image is rebuilt: its recipe, its state file, the idle, disk and failure rules |
| `service` | The shared install and update flow, and the dispatch on the operating system |
| `service/launchd` | What is specific to macOS: the launch agent plist, its path and the `launchctl` commands |
| `service/systemd` | What is specific to Linux: the user unit, its path and the `systemctl` commands |
| `logging` | JSON lines in the OpenTelemetry log data model |
| `metrics` | The Prometheus registry and its `/metrics` endpoint |

Each package with fakes has a `<package>test` package beside it for the tests of other packages.
