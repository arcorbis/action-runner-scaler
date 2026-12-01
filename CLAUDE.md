# Repository rules

## Git

- Identity: an agent commits as `timothee-auffret-agent <334377294+timothee-auffret-agent@users.noreply.github.com>`; the owner commits as `Timothée Auffret <98650963+timothee-auffret@users.noreply.github.com>`. Author equals committer. An agent checks `git config --get user.email` before its first commit.
- Every agent commit ends with the trailer `Co-authored-by: Timothée Auffret <98650963+timothee-auffret@users.noreply.github.com>`.
- Conventional Commits in English: `type(scope): subject`, imperative, lower case, no final period. The body states what was wrong, then what changed; it is written to a file and passed with `-F`.
- `develop` and `main` accept pull requests only. A pull request merges when `ci` and `commits` are green and the owner approved it. The `commits` check requires every commit subject of the pull request to be a Conventional Commit. The squash merge takes the subject of the single commit, or the pull request title when there are several: the title follows the same form. `develop` merges into `main` by a merge commit, never squashed; release-please reads each commit and releases from `main`.
- Only collaborators open pull requests and issues. Fork pull-request workflows need approval.
- A new tag `v*` is never moved or deleted.
- Every test is tried by mutation: break the code, see it fail.

## Prose

Short, plain declarative sentences. No narration, no metaphor, no first or second person, no history.

## Secrets

- No secret, token, key, host name or address in the repository, an image, a log or a command line.
- A configuration file with a secret is passed by path and mounted read-only.

## Public repository

- A workflow of this repository never runs on a self-hosted runner.
- Fork pull-request workflows need approval; the default `GITHUB_TOKEN` is read-only.
