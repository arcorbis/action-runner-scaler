#!/bin/sh
# Entrypoint of the action-runner image.
# Reads the CPU quota of the container from cgroup v2 and exports PYTHON_CPU_COUNT and
# OMP_NUM_THREADS, so os.cpu_count() and nproc report the quota instead of the CPUs of the machine.
# Variables that are already set stay unchanged. Without a quota the environment stays unchanged.

if [ -r /sys/fs/cgroup/cpu.max ]; then
    read -r quota period </sys/fs/cgroup/cpu.max || true
    case "$quota" in
        '' | max | *[!0-9]*) ;;
        *)
            case "$period" in
                '' | *[!0-9]*) period=100000 ;;
            esac
            if [ "$period" -gt 0 ]; then
                cpus=$(((quota + period - 1) / period))
                [ "$cpus" -ge 1 ] || cpus=1
                : "${PYTHON_CPU_COUNT:=$cpus}"
                : "${OMP_NUM_THREADS:=$cpus}"
                export PYTHON_CPU_COUNT OMP_NUM_THREADS
            fi
            ;;
    esac
fi

exec "$@"
