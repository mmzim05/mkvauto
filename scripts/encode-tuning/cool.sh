#!/bin/sh
# Run a command cool: cores 0-3, nice 19, at most 200% CPU, and paused while
# the CPU is above MAX_C (default 75) until it is below RESUME_C (default 65).
# Usage: cool.sh COMMAND [ARGS...]    No sudo needed.
MAX_C=${MAX_C:-75}; RESUME_C=${RESUME_C:-65}
T=$(for d in /sys/class/hwmon/hwmon*; do [ "$(cat $d/name)" = k10temp ] && echo $d/temp1_input; done | head -1)
temp() { echo $(( $(cat "$T") / 1000 )); }
systemd-run --user --scope --quiet -p CPUQuota=200% -p AllowedCPUs=0-3 \
  nice -n 19 "$@" &
pid=$!
# the scope's main process is this child; find its cgroup to freeze/thaw
while kill -0 $pid 2>/dev/null; do
  t=$(temp)
  if [ "$t" -ge "$MAX_C" ]; then
    pkill -STOP -P $pid 2>/dev/null; kill -STOP $pid 2>/dev/null
    echo "cool.sh: ${t}C, paused" >&2
    while [ "$(temp)" -gt "$RESUME_C" ]; do sleep 5; done
    kill -CONT $pid 2>/dev/null; pkill -CONT -P $pid 2>/dev/null
    echo "cool.sh: resumed" >&2
  fi
  sleep 5
done
wait $pid
