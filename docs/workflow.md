# Workflow

Overrides of this repository. Every other value is the default of the `arcorbis-workflow` plugin (`docs/workflow-defaults.md` of `arcorbis/claude-plugins`).

## Project

| Key | Value |
|---|---|
| Project URL | https://github.com/orgs/arcorbis/projects/2 |

## Issue forms

| Key | Value |
|---|---|
| Forms directory | `.github/ISSUE_TEMPLATE/` of `arcorbis/.github` |

## Agents

| Key | Value |
|---|---|
| Gate command | `test -z "$(gofmt -l .)" && go vet ./... && GOOS=linux go vet ./... && go test -race -count=1 ./...`, outside any sandbox: one test binds a loopback socket |
| System test | `go test -race -tags system -count=1 ./internal/systemtest`, against a rootless Podman; `ci.yml` runs it on each pull request that changes the Go code, its modules or the runner image |
