# Architecture

`action-runner-scaler` is one Go binary. `run` serves one scale set per size class of a host, and starts one ephemeral runner per job that GitHub assigns to it.

## Runtime

```mermaid
flowchart LR
  subgraph host["Host"]
    scaler["action-runner-scaler run"]
    token["Bootstrap token file"]
    config["Configuration file"]
    podman["Podman<br/>machine and containers<br/>small, medium, large"]
    tart["tart<br/>macOS VMs<br/>macos"]
    collector["Metrics collector"]
  end

  subgraph platforms["Platforms"]
    github[("GitHub<br/>organization scale sets")]
    bitwarden[("Bitwarden<br/>Secrets Manager")]
    registry[("Image registry")]
  end

  config --> scaler
  token --> scaler
  scaler -- "bws: App private key" --> bitwarden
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
  class config,token fileNode
  class github,bitwarden,registry platformNode
  style host fill:#FF6B1A1A,stroke:#FF6B1A
  style platforms fill:#14233D1A,stroke:#14233D
```

- The configuration file holds identifiers and paths. The bootstrap token opens Bitwarden, which holds the private key of the GitHub App. With `key_file`, the scaler reads the file again each time it asks GitHub for a new installation token. A bad file after a good read keeps the last good key and logs one warning.
- Each class has its own scale set, named after the host and the class, and its own listener goroutine. An error in one class stops every class.
- With a `metrics` object in the configuration, `run` serves Prometheus metrics on the address it names. A collector on the same host scrapes them.

## A job, from waiting to done

```mermaid
sequenceDiagram
  box rgba(20,35,61,0.10) GitHub
    participant github as Scale set
  end
  box rgba(255,107,26,0.12) action-runner-scaler
    participant listener as Listener
    participant scaler as Scaler
    participant pool as Pool
  end
  box rgba(255,107,26,0.06) Host
    participant runtime as Podman or tart
  end

  github->>listener: message: jobs assigned and started
  listener->>scaler: Scale(message)
  scaler->>github: acquire the jobs
  scaler->>scaler: mark busy, stop surplus idle runners
  scaler->>pool: take a place of the class
  scaler->>github: JIT configuration for a unique name
  scaler->>runtime: start one runner
  runtime->>github: the runner takes one job, then exits
  runtime-->>scaler: exited
  scaler->>pool: release the place
  scaler->>github: remove the registration if no job was taken
```

- A runner that exits without a job, when the scaler did not stop it, counts as an early exit. Three early exits pause the class and repair the runtime. The pause doubles at each new pause, up to 30 minutes.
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

  classDef entryNode fill:#F8EDD3,stroke:#B98A3C,color:#14233D
  classDef coreNode fill:#FFE9DB,stroke:#FF6B1A,color:#14233D
  classDef edgeNode fill:#E3E8F1,stroke:#14233D,color:#14233D
  class main,cli entryNode
  class scaler,runner,config,logging coreNode
  class github,podman,tart,credentials,service,metrics edgeNode
```

| Package | Role |
|---|---|
| `cli` | Commands `run`, `install`, `update` and `version` |
| `config` | The configuration file of a host |
| `credentials` | The App key from a file, or the bootstrap token then the App key from Bitwarden |
| `github` | Client, scale sets, message sessions, listeners and runner registrations |
| `scaler` | One runner per assigned job, idle stop, early-exit pause |
| `runner` | Size classes, unique names, the pool of places and the runtime interface |
| `podman` | Runner containers and the Podman machine |
| `tart` | Disposable macOS VMs |
| `service` | The shared install and update flow, and the dispatch on the operating system |
| `service/launchd` | What is specific to macOS: the launch agent plist, its path and the `launchctl` commands |
| `service/systemd` | What is specific to Linux: the user unit, its path and the `systemctl` commands |
| `logging` | JSON lines in the OpenTelemetry log data model |
| `metrics` | The Prometheus registry and its `/metrics` endpoint |

Each package with fakes has a `<package>test` package beside it for the tests of other packages.
