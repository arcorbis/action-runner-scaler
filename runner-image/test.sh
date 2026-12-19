#!/bin/sh
# Runs inside the built image with the flags that action-runner-scaler passes to the small class.
# No --user flag is passed in CI, so the check of the user covers the image default.

fail() {
    echo "FAIL: $1" >&2
    exit 1
}

[ "$(id -u)" -ne 0 ] || fail "the image runs as root"
[ "$(id -un)" = "runner" ] || fail "the user is not runner"

if command -v sudo >/dev/null 2>&1; then fail "sudo is installed"; fi
[ ! -e /etc/sudoers ] || fail "/etc/sudoers exists"
[ ! -d /etc/sudoers.d ] || fail "/etc/sudoers.d exists"

# action-runner-scaler starts /home/runner/bin/Runner.Listener and writes its JIT files to /home/runner.
[ -x /home/runner/bin/Runner.Listener ] || fail "/home/runner/bin/Runner.Listener is missing or not executable"
probe=/home/runner/.write-probe
echo probe >"$probe" 2>/dev/null || fail "/home/runner is not writable"
rm "$probe" 2>/dev/null || fail "/home/runner does not allow removal"

# The small class of action-runner-scaler sets --shm-size 256m.
shm_kib=$(df -k /dev/shm | awk 'NR == 2 { print $2 }')
[ "${shm_kib:-0}" -ge 262144 ] || fail "/dev/shm is smaller than 256 MiB: ${shm_kib:-unknown} KiB"

[ -n "$YQ_VERSION" ] && [ -n "$NODE_VERSION" ] && [ -n "$JQ_VERSION" ] || fail "the version variables are unset"
[ "$RUNNER_TOOL_CACHE" = "/opt/hostedtoolcache" ] || fail "RUNNER_TOOL_CACHE is not /opt/hostedtoolcache"
[ "$AGENT_TOOLSDIRECTORY" = "$RUNNER_TOOL_CACHE" ] || fail "AGENT_TOOLSDIRECTORY differs from RUNNER_TOOL_CACHE"

case "$(uname -m)" in
    x86_64) cache_arch=x64 ;;
    aarch64) cache_arch=arm64 ;;
    *) fail "unsupported architecture $(uname -m)" ;;
esac

node_root="$RUNNER_TOOL_CACHE/node/$NODE_VERSION/$cache_arch"
[ -f "$node_root.complete" ] || fail "Node is not in the tool cache"
node_version="$("$node_root/bin/node" --version 2>&1)" || true
[ "$node_version" = "v$NODE_VERSION" ] || fail "Node is not $NODE_VERSION: $node_version"
command -v node >/dev/null 2>&1 || fail "node is not on PATH"
path_node_version="$(node --version 2>&1)" || true
[ "$path_node_version" = "v$NODE_VERSION" ] || fail "node on PATH is not $NODE_VERSION: $path_node_version"
npm --version >/dev/null 2>&1 || fail "npm on PATH does not run"
gh_version="$(gh --version 2>&1 | head -n 1)" || true
case "$gh_version" in "gh version ${GH_VERSION:-unset} "*) ;; *) fail "gh is not ${GH_VERSION:-set}: $gh_version" ;; esac
jq_version="$(jq --version 2>&1)" || true
[ "$jq_version" = "jq-${JQ_VERSION:-unset}" ] || fail "jq is not ${JQ_VERSION:-set}: $jq_version"

yq --version | grep -F "v$YQ_VERSION" >/dev/null || fail "yq is not $YQ_VERSION"

git --version >/dev/null 2>&1 || fail "git is missing"

for directory in /home/runner/_work /home/runner/_diag /tmp; do
    probe="$directory/.write-probe"
    echo probe >"$probe" 2>/dev/null || fail "$directory is not writable"
    rm -f "$probe"
    script="$directory/.exec-probe.sh"
    printf '#!/bin/sh\nexit 0\n' >"$script" 2>/dev/null || fail "$directory is not writable"
    chmod +x "$script" 2>/dev/null || fail "$directory does not allow chmod"
    "$script" 2>/dev/null || { rm -f "$script"; fail "$directory does not allow execution"; }
    rm -f "$script"
done

# Setup actions install into the tool cache.
probe="$RUNNER_TOOL_CACHE/.write-probe"
mkdir "$probe" 2>/dev/null || fail "the tool cache is not writable"
echo probe >"$probe/file" 2>/dev/null || { rmdir "$probe" 2>/dev/null; fail "the tool cache is not writable"; }
rm -rf "$probe"

# Build tools and Playwright write ~/.cache.
mkdir -p "$HOME/.cache" 2>/dev/null || fail "$HOME/.cache is not writable"
probe="$HOME/.cache/.write-probe"
echo probe >"$probe" 2>/dev/null || fail "$HOME/.cache is not writable"
rm -f "$probe"

if [ -n "$EXPECT_CPUS" ]; then
    nproc_count="$(nproc)"
    [ "$nproc_count" = "$EXPECT_CPUS" ] || fail "nproc is not $EXPECT_CPUS: $nproc_count"

    hook=${ACTIONS_RUNNER_HOOK_JOB_COMPLETED:-}
    [ -x "$hook" ] || fail "the completed-job hook is missing or not executable"
    resources=$(sh -e "$hook") || fail "the completed-job hook failed"
    printf '%s\n' "$resources" | grep -Eq '^Peak memory \(bytes\): [1-9][0-9]*$' || fail "peak memory is missing"
    printf '%s\n' "$resources" | grep -Fxq 'Memory limit (bytes): 2147483648' || fail "the 2 GiB limit is missing"
    printf '%s\n' "$resources" | grep -Eq '^oom_kill [0-9]+$' || fail "OOM events are missing"
    printf '%s\n' "$resources" | grep -Eq '^usage_usec [0-9]+$' || fail "CPU usage is missing"
fi

echo "all checks passed"
