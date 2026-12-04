#!/usr/bin/env bash
# Run as root on a disposable Ubuntu runner VM. These probes do not stop the runner.
set -euo pipefail

signals=/var/log/superplane-audit/signals.jsonl
boot_id=$(</proc/sys/kernel/random/boot_id)
systemctl is-active --quiet auditd.service
auditctl -l | grep sp_signal

wait_for_record() {
  for _ in {1..20}; do
    if jq -es --arg boot "$boot_id" --argjson target "$1" --arg uid "$2" --arg exe "$3" \
      --arg arg "$4" --arg sender "$5" '
        any(.[]; .boot_id == $boot and .signal == 15 and
          (.target_pids | index($target)) != null and
          (.records[0] | contains(" success=yes exit=0 ") and contains(" uid=" + $uid + " ") and
            contains(" exe=\"" + $exe + "\"") and test(" a0=(f{8})?" + $arg + " ") and
            ($sender == "" or contains(" pid=" + $sender + " "))))' "$signals" >/dev/null; then
      return
    fi
    sleep 0.25
  done
  echo "No successful SIGTERM record for target $1" >&2
  return 1
}

# Python sets up a separate process group without racing the sender.
target_dir=$(mktemp -d)
chmod 1777 "$target_dir"
trap 'rm -rf "$target_dir"' EXIT
runuser -u ubuntu -- /usr/bin/python3 - "$target_dir/pid" <<'PY' &
import os
from pathlib import Path
import sys
os.setsid()
Path(sys.argv[1]).write_text(str(os.getpid()))
os.execl('/usr/bin/sleep', 'sleep', '30')
PY
task_target=$!
for _ in {1..20}; do
  [ -s "$target_dir/pid" ] && break
  sleep 0.1
done
pid=$(<"$target_dir/pid")
runuser -u ubuntu -- /usr/bin/kill -TERM -- "-$pid"
wait "$task_target" || true
wait_for_record "$pid" "$(id -u ubuntu)" /usr/bin/kill "$(printf '%x' "$((-pid & 0xffffffff))")" ""

/usr/bin/sleep 30 &
pid=$!
unit="superplane-audit-pidfd-$pid"
sender=$(systemd-run --quiet --unit="$unit" --wait --pipe /usr/bin/python3 -c '
import os, signal, sys
fd = os.pidfd_open(int(sys.argv[1]))
print(os.getpid(), fd, flush=True)
signal.pidfd_send_signal(fd, signal.SIGTERM)
' "$pid")
wait "$pid" || true
read -r sender_pid fd <<< "$sender"
wait_for_record "$pid" 0 "$(readlink -f /usr/bin/python3)" "$(printf '%x' "$fd")" "$sender_pid"
echo 'Runner audit smoke check passed.'
