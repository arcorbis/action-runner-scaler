# Workflow

Overrides of this repository. Every other value is the default of the `arcorbis-workflow` plugin (`docs/workflow-defaults.md` of `arcorbis/claude-plugins`).

## Project

| Key | Value |
|---|---|
| Project URL | https://github.com/orgs/arcorbis/projects/2 |

## Agents

| Key | Value |
|---|---|
| Gate command | `test -z "$(gofmt -l .)" && go vet ./... && GOOS=linux go vet ./... && go test -race -count=1 ./...`, outside any sandbox: one test binds a loopback socket |
