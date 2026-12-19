#!/bin/sh

cgroup=/sys/fs/cgroup

if read -r peak 2>/dev/null <"$cgroup/memory.peak"; then
    printf 'Peak memory (bytes): %s\n' "$peak"
fi
if read -r limit 2>/dev/null <"$cgroup/memory.max"; then
    printf 'Memory limit (bytes): %s\n' "$limit"
fi
if [ -r "$cgroup/memory.events" ]; then
    printf 'Memory events:\n'
    cat "$cgroup/memory.events" || true
fi
if [ -r "$cgroup/cpu.stat" ]; then
    printf 'CPU statistics:\n'
    cat "$cgroup/cpu.stat" || true
fi
