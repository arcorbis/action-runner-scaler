#!/bin/sh
# Prepares the guest of a build: SSH, Xcode with its iOS platform, and the GitHub runner.
#
# Usage: provision.sh <Xcode version> <runner version> <runner sha256> <public key>
set -eu

# ---- Settings ----------------------------------------------------------------

sshd_file='/etc/ssh/sshd_config.d/00-action-runner.conf'
xcode='/Applications/Xcode.app'
# The iOS platform and the work of one job, once Xcode is copied.
required_free_gb=25

fail() {
  echo "provision.sh: $1" >&2
  exit 2
}

# ---- Arguments ---------------------------------------------------------------

[ $# -eq 4 ] || fail "usage: provision.sh <Xcode version> <runner version> <runner sha256> <public key>"
xcode_version=$1
runner_version=$2
runner_sha256=$3
key=$4
archive="actions-runner-osx-arm64-${runner_version#v}.tar.gz"

# ---- Checks before the setup -------------------------------------------------

check_key() {
  case $key in
    ssh-ed25519\ *) ;;
    *) fail "the public key is not an ssh-ed25519 key" ;;
  esac
}

check_free_space() {
  free_gb=$(df -g / | awk 'NR == 2 { print $4 }')
  [ "$free_gb" -ge "$required_free_gb" ] ||
    fail "the guest disk has $free_gb GB free, not $required_free_gb, after grow-disk.sh"
}

check_xcode_copy() {
  [ -r "$xcode/Contents/Info.plist" ] || fail "no Xcode was copied to $xcode"
}

# ---- SSH: the public key only ------------------------------------------------

install_key() {
  mkdir -p "$HOME/.ssh"
  chmod 0700 "$HOME/.ssh"
  printf '%s\n' "$key" >"$HOME/.ssh/authorized_keys"
  chmod 0600 "$HOME/.ssh/authorized_keys"
}

configure_sshd() {
  printf 'PubkeyAuthentication yes\nPasswordAuthentication no\nKbdInteractiveAuthentication no\n' |
    sudo -n tee "$sshd_file" >/dev/null
  sudo -n chmod 0644 "$sshd_file"
}

# The Golden Gate base can ship an ECDSA public file that disagrees with its host key.
repair_host_key() {
  sudo -n /bin/sh -c '
    host_key=/etc/ssh/ssh_host_ecdsa_key
    if [ -f "$host_key" ]; then
        /usr/bin/ssh-keygen -y -f "$host_key" >"$host_key.pub"
    fi
'
}

# expect_ssh <setting> <message>
expect_ssh() {
  printf '%s\n' "$ssh_settings" | grep -iqx "$1" || fail "$2"
}

check_ssh() {
  sudo -n /usr/sbin/sshd -t
  [ "$(cat "$HOME/.ssh/authorized_keys")" = "$key" ] || fail "the scaler public key was not installed"
  ssh_settings=$(sudo -n /usr/sbin/sshd -T)
  expect_ssh 'pubkeyauthentication yes' "SSH public-key authentication is disabled"
  expect_ssh 'passwordauthentication no' "SSH password authentication is enabled"
  expect_ssh 'kbdinteractiveauthentication no' "SSH keyboard-interactive authentication is enabled"
}

# ---- Xcode and the iOS simulator ---------------------------------------------

# The owner accepts the Xcode licence in the image as a standing choice.
set_up_xcode() {
  sudo -n xcode-select --switch "$xcode"
  sudo -n xcodebuild -license accept
  sudo -n xcodebuild -runFirstLaunch
  found_version=$(xcodebuild -version | awk 'NR == 1 { print $2 }')
  [ "$found_version" = "$xcode_version" ] ||
    fail "the copied Xcode is version $found_version, not $xcode_version"
}

# has_ios_runtime <release>
has_ios_runtime() {
  xcrun simctl list runtimes | awk -v sdk="$1" '
    $1 == "iOS" && $0 !~ /unavailable/ {
      split($2, version, ".")
      if (version[1] "." version[2] == sdk) found = 1
    }
    END { exit !found }
  '
}

install_ios_platform() {
  ios_release=$(xcrun --sdk iphonesimulator --show-sdk-version | cut -d. -f1,2)
  [ -n "$ios_release" ] || fail "Xcode did not report the iOS simulator SDK"
  has_ios_runtime "$ios_release" || xcodebuild -downloadPlatform iOS
  has_ios_runtime "$ios_release" || fail "the iOS $ios_release simulator runtime is unavailable"
}

# ---- GitHub runner -----------------------------------------------------------

download_runner() {
  curl -fsSL -o "$work/$archive" "https://github.com/actions/runner/releases/download/$runner_version/$archive"
  printf '%s  %s\n' "$runner_sha256" "$work/$archive" | shasum -a 256 -c -
}

install_runner() {
  rm -rf "$HOME/actions-runner"
  mkdir "$HOME/actions-runner"
  tar -xzf "$work/$archive" -C "$HOME/actions-runner"
  [ -x "$HOME/actions-runner/bin/Runner.Listener" ] || fail "the GitHub runner executable is missing"
}

# ---- Run ---------------------------------------------------------------------

# The braces make sh read the whole run before it starts, and no command reads the script as its input.
{
  check_key
  check_free_space
  check_xcode_copy

  install_key
  configure_sshd
  repair_host_key
  check_ssh

  set_up_xcode
  install_ios_platform

  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  download_runner
  install_runner

  /bin/sync
} </dev/null
