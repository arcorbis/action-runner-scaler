#!/bin/sh
# Checks a clone of a new image over SSH: the runner, a Swift test and the boot of one iPhone simulator.
set -eu

fail() {
  echo "verify.sh: $1" >&2
  exit 2
}

# ---- Checks ------------------------------------------------------------------

check_runner() {
  [ -x "$HOME/actions-runner/bin/Runner.Listener" ] || fail "the GitHub runner executable is missing"
}

check_swift() {
  mkdir "$work/Probe"
  cd "$work/Probe"
  swift package init --type library
  swift test
}

check_simulator() {
  device=$(xcrun simctl list devices available | grep -m 1 'iPhone' | grep -oE '[0-9A-F]{8}(-[0-9A-F]{4}){3}-[0-9A-F]{12}')
  [ -n "$device" ] || fail "no iPhone simulator is available"
  xcrun simctl boot "$device"
  xcrun simctl bootstatus "$device"
  xcrun simctl shutdown "$device"
}

# ---- Run ---------------------------------------------------------------------

# The braces make sh read the whole run before it starts, and no command reads the script as its input.
{
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  check_runner
  check_swift
  check_simulator
} </dev/null
