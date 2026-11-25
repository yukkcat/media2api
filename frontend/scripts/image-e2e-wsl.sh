#!/bin/sh
set -eu
# Internal helper: arguments are passed directly, never interpolated into -c.
mode=$1
shift
if [ "$mode" = start ]; then
  pid_file=$1
  shift
  printf '%s\n' "$$" > "$pid_file"
  exec "$@"
fi
if [ "$mode" = stop ]; then
  child_pid=$1
  marker=$2
  case "$child_pid" in ''|*[!0-9]*) exit 2;; esac
  owned() {
    test -r "/proc/$child_pid/environ" &&
      tr '\000' '\n' < "/proc/$child_pid/environ" |
      grep -Fxq "MEDIA2API_F5_CHILD_MARKER=$marker"
  }
  if owned; then
    /bin/kill -TERM -- "-$child_pid"
    sleep 2
    if owned; then /bin/kill -KILL -- "-$child_pid"; fi
  fi
  exit 0
fi
exit 2
