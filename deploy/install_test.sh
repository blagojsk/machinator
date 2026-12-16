#!/usr/bin/env bash
# install_test.sh drives deploy/install.sh end to end against a real systemd,
# a real Docker socket and a real journal — the three things no unit test can
# fake. It runs on a developer's Mac (it needs the Go toolchain to build the
# release it serves) and does the actual install inside an OrbStack Linux
# machine as root, over `orb run`; it is not itself part of the release and
# never runs on a target host.
#
# Usage: deploy/install_test.sh [machine-name]
# Defaults to the "ubuntu" machine from CLAUDE.md's manual verification
# section (`orb create ubuntu`). The machine is left exactly as it was found:
# every install this script makes, it undoes, whether or not the assertions
# below it passed.
set -euo pipefail

MACHINE=${1:-ubuntu}
REL_VERSION=v0.0.0-test
PORT=${MACHINATOR_INSTALL_TEST_PORT:-18098}
REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd)
REMOTE_REPO="/mnt/mac${REPO_ROOT}"

pass=0
fail=0

log() { printf '%s\n' "$*" >&2; }

# check NAME COMMAND... runs COMMAND inside the machine as root and records a
# pass or fail — every assertion goes through this one place so the summary
# at the end is complete even when an early check fails.
check() {
	name=$1
	shift
	if orb run -m "$MACHINE" -u root "$@" >/tmp/install_test_check.out 2>&1; then
		log "PASS: $name"
		pass=$((pass + 1))
	else
		log "FAIL: $name"
		sed 's/^/    /' /tmp/install_test_check.out >&2
		fail=$((fail + 1))
	fi
}

# undo_install removes everything an agent install writes, default paths and
# the monitor-only case's paths alike.
undo_install() {
	orb run -m "$MACHINE" -u root bash -c '
		systemctl disable --now machinator-agent >/dev/null 2>&1 || true
		rm -f /etc/systemd/system/machinator-agent.service
		systemctl daemon-reload || true
		rm -rf /etc/machinator /etc/machinator-agent /opt/machinator-agent
		rm -f /usr/local/bin/machinator /usr/local/bin/mach
	' || true
}

remote_tmp=""
cleanup() {
	# Runs on every exit, success or failure: an assertion failing above must
	# not leave a unit, a binary or a fake release directory behind.
	log "cleaning up $MACHINE..."
	undo_install
	if [ -n "$remote_tmp" ]; then
		orb run -m "$MACHINE" -u root env REMOTE_TMP="$remote_tmp" PORT="$PORT" bash -c '
			pkill -f "http.server $PORT" >/dev/null 2>&1 || true
			rm -rf "$REMOTE_TMP"
		' || true
	fi
}
trap cleanup EXIT

command -v orb >/dev/null 2>&1 || {
	log "orb is not installed; this test only runs against an OrbStack machine"
	exit 1
}
orb list 2>/dev/null | grep -q "^${MACHINE} " || {
	log "no OrbStack machine named '$MACHINE'; create one with: orb create ubuntu"
	exit 1
}

log "building the release install.sh will download..."
make -C "$REPO_ROOT" linux VERSION="$REL_VERSION" >&2

arch=$(orb run -m "$MACHINE" uname -m)
case "$arch" in
x86_64) arch=amd64 ;;
aarch64) arch=arm64 ;;
*)
	log "unsupported machine architecture: $arch"
	exit 1
	;;
esac

log "staging a fake release for linux/$arch on $MACHINE..."
remote_tmp=$(orb run -m "$MACHINE" -u root mktemp -d)
orb run -m "$MACHINE" -u root env \
	REMOTE_TMP="$remote_tmp" REMOTE_REPO="$REMOTE_REPO" REL_VERSION="$REL_VERSION" \
	bash -c '
		set -e
		cd "$REMOTE_TMP"
		for a in amd64 arm64; do
			cp "$REMOTE_REPO/dist/machinator-linux-$a" machinator
			chmod +x machinator
			tar -czf "machinator_${REL_VERSION}_linux_${a}.tar.gz" machinator
			rm machinator
		done
		sha256sum machinator_*.tar.gz > checksums.txt
		chmod -R a+r .
	'

log "serving it over python3 http.server on port $PORT..."
orb run -m "$MACHINE" -u root env REMOTE_TMP="$remote_tmp" PORT="$PORT" bash -c '
	cd "$REMOTE_TMP"
	setsid nohup python3 -m http.server "$PORT" >httpd.log 2>&1 </dev/null &
	disown
'
for _ in $(seq 1 20); do
	orb run -m "$MACHINE" curl -fsS -o /dev/null "http://127.0.0.1:$PORT/checksums.txt" 2>/dev/null && break
	sleep 0.5
done

log "running install.sh agent as root on $MACHINE..."
orb run -m "$MACHINE" -u root sh "$REMOTE_REPO/deploy/install.sh" agent \
	--source "http://127.0.0.1:$PORT" --version "$REL_VERSION" \
	--hub http://x --token t

log "asserting..."
check "binary installed, executable" test -x /usr/local/bin/machinator
check "mach symlink installed" test -L /usr/local/bin/mach
check "agent.env mode is 0600" bash -c '[ "$(stat -c %a /etc/machinator/agent.env)" = "600" ]'
check "unit is enabled" systemctl is-enabled --quiet machinator-agent
check "unit is active" systemctl is-active --quiet machinator-agent
check "journal shows the agent starting" bash -c \
	'journalctl -u machinator-agent --no-pager | grep -q "agent starting"'

check "default unit keeps the default paths" bash -c \
	'grep -qx "ExecStart=/usr/local/bin/machinator agent" /etc/systemd/system/machinator-agent.service &&
		grep -qx "EnvironmentFile=/etc/machinator/agent.env" /etc/systemd/system/machinator-agent.service &&
		grep -q "^ReadWritePaths=.* /usr/local/bin$" /etc/systemd/system/machinator-agent.service'

undo_install

log "running a monitor-only install.sh agent with its own paths and the token on stdin..."
mon_token=monitor-token-0123456789
mon_args="agent --source http://127.0.0.1:$PORT --version $REL_VERSION --hub http://x --token -
	--bin-dir /opt/machinator-agent --config-dir /etc/machinator-agent
	--units shop*.service,caddy.service --timers shop-backup.timer=26h
	--certs shop.example.com,blog.example.com@127.0.0.1:8443 --monitor-only"
# shellcheck disable=SC2086
printf '%s\r\n' "$mon_token" | orb run -m "$MACHINE" -u root sh "$REMOTE_REPO/deploy/install.sh" $mon_args
unit=/etc/systemd/system/machinator-agent.service
env_file=/etc/machinator-agent/agent.env
check "monitor-only: ExecStart uses the bin dir" grep -qx "ExecStart=/opt/machinator-agent/machinator agent" $unit
check "monitor-only: EnvironmentFile uses the config dir" grep -qx "EnvironmentFile=$env_file" $unit
check "monitor-only: ReadWritePaths drops the bin dir" bash -c \
	"grep -qx 'ReadWritePaths=/var/run/docker.sock /run/dbus/system_bus_socket' $unit"
check "monitor-only: binary and mach link in the bin dir" bash -c \
	'test -x /opt/machinator-agent/machinator && test -L /opt/machinator-agent/mach'
check "monitor-only: /usr/local/bin/machinator was not written" bash -c \
	'! test -e /usr/local/bin/machinator && ! test -e /usr/local/bin/mach && ! test -e /etc/machinator'
check "monitor-only: agent.env mode is 0600" bash -c "[ \"\$(stat -c %a $env_file)\" = 600 ]"
check "monitor-only: agent.env holds the token" grep -qxF "MACHINATOR_AGENT_TOKEN=$mon_token" "$env_file"
check "monitor-only: agent.env holds the unit list" \
	grep -qxF "MACHINATOR_AGENT_UNITS=shop*.service,caddy.service" "$env_file"
check "monitor-only: agent.env holds the timer list" \
	grep -qxF "MACHINATOR_AGENT_TIMERS=shop-backup.timer=26h" "$env_file"
check "monitor-only: agent.env holds the certificate list" \
	grep -qxF "MACHINATOR_AGENT_CERTS=shop.example.com,blog.example.com@127.0.0.1:8443" "$env_file"
check "monitor-only: agent.env sets monitor-only" grep -qxF "MACHINATOR_AGENT_MONITOR_ONLY=true" "$env_file"
check "monitor-only: the token is not on the install's argv" bash -c \
	"case '$mon_args' in *$mon_token*) exit 1 ;; esac"
check "monitor-only: unit is active" systemctl is-active --quiet machinator-agent

undo_install

log "asserting a bad --units value is refused..."
check "a --units value holding whitespace is refused and writes nothing" bash -c "
	! sh $REMOTE_REPO/deploy/install.sh agent --source http://127.0.0.1:$PORT --version $REL_VERSION \
		--hub http://x --token t --units 'a b' >/dev/null 2>&1 &&
	! test -e /etc/machinator && ! test -e /usr/local/bin/machinator"

log "running an install.sh agent with its tokens in --env-file..."
env_token=env-file-token-0123456789
orb run -m "$MACHINE" -u root bash -c "
	printf 'MACHINATOR_AGENT_TOKEN=$env_token\n' >/root/install.env && chmod 0600 /root/install.env &&
	sh $REMOTE_REPO/deploy/install.sh agent --source http://127.0.0.1:$PORT --version $REL_VERSION \
		--hub http://x --env-file /root/install.env"
check "env-file: agent.env holds the token" grep -qxF "MACHINATOR_AGENT_TOKEN=$env_token" /etc/machinator/agent.env
check "env-file: the unit is active" systemctl is-active --quiet machinator-agent
orb run -m "$MACHINE" -u root rm -f /root/install.env

undo_install

log "asserting a bad --env-file is refused..."
check "an --env-file naming another variable is refused and writes nothing" bash -c "
	printf 'MACHINATOR_AGENT_TOKEN=t\nPATH=/x\n' >/root/bad.env &&
	! sh $REMOTE_REPO/deploy/install.sh agent --source http://127.0.0.1:$PORT --version $REL_VERSION \
		--hub http://x --env-file /root/bad.env >/dev/null 2>&1 &&
	! test -e /etc/machinator && ! test -e /usr/local/bin/machinator; rm -f /root/bad.env"
check "an --env-file that does not exist is refused" bash -c "
	! sh $REMOTE_REPO/deploy/install.sh agent --hub http://x --env-file /root/missing.env >/dev/null 2>&1"
check "--env-file with --token is refused" bash -c "
	printf 'MACHINATOR_AGENT_TOKEN=t\n' >/root/both.env &&
	! sh $REMOTE_REPO/deploy/install.sh agent --hub http://x --env-file /root/both.env --token t >/dev/null 2>&1;
	rm -f /root/both.env"

log ""
log "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
