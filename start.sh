#!/bin/sh
# ARTEX supervisor startup script (Linux / macOS / Docker ENTRYPOINT)
#
# Usage:
#   ./start.sh                           Run in foreground (Ctrl-C to stop)
#   nohup ./start.sh >artex.log 2>&1 &   Keep running in the background
#   ./start.sh -addr :9000               Pass additional arguments unchanged to artex
#
# Its only job is to start artex and decide whether to restart it based on its exit code.
#
#   0      Normal user stop        → exit loop
#   75     Program requested restart → restart immediately (the page requested an update or rollback)
#   Other  Crash                   → restart with backoff (1→2→4... up to 60 seconds)
#
# Downloads, SHA256 verification, and replacement are deliberately not handled here. Implementing
# those in both sh and bat creates two versions of the most failure-sensitive logic: if a replacement
# binary cannot run, this script would faithfully keep relaunching it, leaving the user to recover
# manually. Verification and replacement therefore stay in Go (the selfupdate package), where artex
# performs them at startup; this script stays simple.
set -u

cd "$(dirname "$0")" || exit 1

BIN=./artex
[ -x "$BIN" ] || { echo "[artex] Executable not found: $BIN" >&2; exit 1; }

RESTART_CODE=75
MAX_DELAY=60

child=0
stopping=0

# Forward stop signals to the artex process.
#
# This is required under Docker: docker stop sends SIGTERM only to PID 1 (this script),
# not to child processes. Without forwarding, artex cannot shut down gracefully and is
# killed with SIGKILL after 10 seconds, interrupting running tasks.
forward() {
	stopping=1
	if [ "$child" -ne 0 ]; then
		kill -TERM "$child" 2>/dev/null || true
	fi
}
trap forward INT TERM

delay=1
while :; do
	"$BIN" "$@" &
	child=$!

	# A signal interrupts wait and makes it return >128. The child may still be shutting
	# down gracefully, so wait again to get its actual exit code.
	wait "$child"
	code=$?
	if [ "$code" -gt 128 ]; then
		wait "$child"
		code=$?
	fi
	child=0

	if [ "$stopping" -eq 1 ]; then
		echo "[artex] Stopped"
		exit 0
	fi

	case "$code" in
		0)
			echo "[artex] Exited normally"
			exit 0
			;;
		"$RESTART_CODE")
			# Update/rollback is ready; on restart artex completes the replacement at startup (see selfupdate.Bootstrap).
			echo "[artex] Restart requested (applying new version)..."
			delay=1
			;;
		*)
			echo "[artex] Exited abnormally (code=$code), restarting in ${delay}s" >&2
			sleep "$delay"
			delay=$((delay * 2))
			[ "$delay" -gt "$MAX_DELAY" ] && delay=$MAX_DELAY
			;;
	esac
done
