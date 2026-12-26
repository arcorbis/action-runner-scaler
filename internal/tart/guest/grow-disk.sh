#!/bin/sh
# Grows the APFS container of / to the whole disk that tart set --disk-size enlarged. Runs in the guest of a build.
set -eu

fail() {
  echo "grow-disk.sh: $1" >&2
  exit 2
}

# ---- Steps -------------------------------------------------------------------

find_disk() {
  store=$(diskutil info / | awk '/APFS Physical Store/ { print $NF }')
  case $store in
    disk*s*) disk=${store%s*} ;;
    *) fail "diskutil names no APFS physical store for /" ;;
  esac
}

# The recovery container sits after the system container, so it hides the space that tart adds.
erase_recovery() {
  recovery=$(diskutil list "$disk" | awk '/Apple_APFS_Recovery/ { print $NF }')
  [ -n "$recovery" ] || return 0
  sudo -n diskutil eraseVolume free free "$recovery" ||
    fail "the recovery container $recovery could not be erased; the tart FAQ gives the steps in recovery mode"
}

grow_container() {
  # repairDisk asks to confirm the rewrite of the partition map.
  yes | sudo -n diskutil repairDisk "$disk" >/dev/null
  sudo -n diskutil apfs resizeContainer "$store" 0
}

# ---- Run ---------------------------------------------------------------------

# The braces make sh read the whole run before it starts, and no command reads the script as its input.
{
  find_disk
  erase_recovery
  grow_container
} </dev/null
