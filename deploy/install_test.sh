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
# The user of the --user cases, not the README's machinator-agent, so that removing it removes nothing real.
WATCHER=machinator-agent-test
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
# the monitor-only case's paths alike. The proxy's user is removed only when
# this run made it (proxy_user_was_there is set once the machine is known).
proxy_user_was_there=yes
undo_install() {
	orb run -m "$MACHINE" -u root env WATCHER="$WATCHER" KEEP_PROXY_USER="$proxy_user_was_there" bash -c '
		systemctl disable --now machinator-agent >/dev/null 2>&1 || true
		for u in machinator-docker-proxy.socket machinator-docker-proxy.service; do
			systemctl disable --now "$u" >/dev/null 2>&1 || true
			rm -f "/etc/systemd/system/$u"
		done
		rm -f /etc/systemd/system/machinator-agent.service "/etc/polkit-1/rules.d/49-$WATCHER.rules"
		userdel "$WATCHER" >/dev/null 2>&1 || true
		[ -n "$KEEP_PROXY_USER" ] || userdel machinator-docker-proxy >/dev/null 2>&1 || true
		rm -rf /var/lib/machinator-agent-test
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
# Not grep -q: it stops reading at the match, and pipefail then takes orb's broken pipe for a missing machine.
orb list 2>/dev/null | grep "^${MACHINE} " >/dev/null || {
	log "no OrbStack machine named '$MACHINE'; create one with: orb create ubuntu"
	exit 1
}

orb run -m "$MACHINE" id machinator-docker-proxy >/dev/null 2>&1 || proxy_user_was_there=""

log "building the release install.sh will download..."
make -C "$REPO_ROOT" linux >&2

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

undo_install

base="sh $REMOTE_REPO/deploy/install.sh agent --source http://127.0.0.1:$PORT --version $REL_VERSION --hub http://x"
env_file=/etc/machinator/agent.env
unit=/etc/systemd/system/machinator-agent.service
nothing_written="! id $WATCHER >/dev/null 2>&1 && ! test -e /etc/machinator &&
	! test -e /usr/local/bin/machinator && ! test -e $unit"
# refused STATUS MESSAGE ARGS: an install that exits STATUS saying MESSAGE, on a machine with nothing installed.
refused() {
	check "refused: $3" bash -c "
		out=\$($base $3 2>&1); [ \$? -eq $1 ] && grep -qF -- '$2' <<<\"\$out\" && $nothing_written"
}

log "asserting a first install with no token..."
refused 2 "no agent token: give --token or MACHINATOR_AGENT_TOKEN in --env-file; $env_file holds none" ""
check "no-start: the first install needs no token and says it was not started" bash -c \
	"$base --no-start | tail -n 1 | grep -qx 'machinator-agent is installed and was not started'"
check "no-start: agent.env holds an empty token" grep -qx "MACHINATOR_AGENT_TOKEN=" $env_file
check "no-start: the unit is neither enabled nor active" bash -c \
	'! systemctl is-enabled --quiet machinator-agent && ! systemctl is-active --quiet machinator-agent'
undo_install

log "asserting an upgrade keeps the token..."
kept_token=kept-token-0123456789
printf '%s\n' "$kept_token" | orb run -m "$MACHINE" -u root sh -c "$base --token -"
pid=$(orb run -m "$MACHINE" systemctl show machinator-agent -p MainPID --value)
check "upgrade: the token is kept, mode 0600, and printed nowhere" bash -c "
	out=\$($base --no-start 2>&1) && ! grep -qF $kept_token <<<\"\$out\" &&
	grep -qx MACHINATOR_AGENT_TOKEN=$kept_token $env_file && [ \"\$(stat -c '%U:%G %a' $env_file)\" = 'root:root 600' ]"
check "upgrade: --no-start left the running agent alone" \
	bash -c "[ \"\$(systemctl show machinator-agent -p MainPID --value)\" = $pid ]"
check "env-file with the GitHub token alone keeps the agent token" bash -c "
	printf 'MACHINATOR_GITHUB_TOKEN=gh-test-token\n' >/root/gh.env &&
	out=\$($base --env-file /root/gh.env --no-start 2>&1) && rm /root/gh.env &&
	! grep -qE '$kept_token|gh-test-token' <<<\"\$out\" && grep -qx MACHINATOR_AGENT_TOKEN=$kept_token $env_file"
undo_install

log "asserting a --user install..."
watch="--token t --monitor-only --user $WATCHER"
refused 2 "--user takes --docker none or --docker-proxy" "$watch --docker /var/run/docker.sock"
refused 2 "--user needs --docker none or --docker-proxy" "$watch"
check "user: installs, not started" bash -c "$base $watch --docker none --no-start"
check "user: no home and a nologin shell" bash -c \
	"getent passwd $WATCHER | grep -qE ':/nonexistent:(/usr)?/sbin/nologin\$' && ! test -e /nonexistent"
check "user: in its own group only" bash -c "[ \"\$(id -nG $WATCHER)\" = $WATCHER ]"
check "user: agent.env is 0640 root:$WATCHER" \
	bash -c "[ \"\$(stat -c '%U:%G %a' $env_file)\" = 'root:$WATCHER 640' ]"
check "user: the unit runs as it" grep -qx "User=$WATCHER" $unit
check "user: no polkit rule names it" bash -c "! grep -rqs $WATCHER /etc/polkit-1/rules.d"
check "user: the agent starts" bash -c "systemctl enable --now machinator-agent && sleep 2 &&
	systemctl is-active --quiet machinator-agent"
check "user: systemd answers it as the user" bash -c \
	"[ \"\$(systemctl show machinator-agent -p User --value)\" = $WATCHER ]"
check "user: the process has no capability" bash -c \
	'grep -qx "CapEff:.0000000000000000" /proc/$(systemctl show machinator-agent -p MainPID --value)/status'
undo_install

log "asserting --docker-proxy on a host without the docker group..."
check "proxy: refused without Docker, nothing written" bash -c "
	mkdir /root/nodocker && printf '#!/bin/sh\\n[ \"\$2\" != docker ] && exec /usr/bin/getent \"\$@\"\\nexit 2\\n' \\
		>/root/nodocker/getent && chmod +x /root/nodocker/getent &&
	out=\$(PATH=/root/nodocker:\$PATH $base $watch --docker-proxy 2>&1); status=\$?; rm -rf /root/nodocker;
	[ \$status -eq 1 ] && grep -qF -- '--docker-proxy needs Docker: no group docker' <<<\"\$out\" && $nothing_written"

if orb run -m "$MACHINE" -u root bash -c 'getent group docker >/dev/null && test -S /var/run/docker.sock'; then
	log "asserting --docker-proxy..."
	check "proxy: installs, not started" bash -c "$base $watch --docker-proxy --no-start"
	check "proxy: agent.env points the agent at the proxy, read-only" bash -c \
		"grep -qx MACHINATOR_AGENT_DOCKER=/run/machinator-docker-proxy.sock $env_file &&
		grep -qx MACHINATOR_AGENT_DOCKER_READ_ONLY=true $env_file"
	check "proxy: the socket is for the agent's group" \
		grep -qx "SocketGroup=$WATCHER" /etc/systemd/system/machinator-docker-proxy.socket
	check "proxy: neither user is in another group" bash -c \
		"[ \"\$(id -nG $WATCHER)\" = $WATCHER ] && [ \"\$(id -nG machinator-docker-proxy)\" = machinator-docker-proxy ]"
	check "proxy: the socket is neither enabled nor active" bash -c \
		'! systemctl is-enabled --quiet machinator-docker-proxy.socket &&
		! systemctl is-active --quiet machinator-docker-proxy.socket'
	check "proxy: switched on, only root and the agent's group can open its socket" bash -c \
		"systemctl enable --now machinator-docker-proxy.socket &&
		[ \"\$(stat -c '%U:%G %a' /run/machinator-docker-proxy.sock)\" = 'root:$WATCHER 660' ]"
	check "proxy: taken away again" bash -c "$base $watch --docker none --no-start &&
		! test -e /etc/systemd/system/machinator-docker-proxy.socket &&
		! test -e /etc/systemd/system/machinator-docker-proxy.service &&
		! test -e /run/machinator-docker-proxy.sock &&
		! systemctl is-active --quiet machinator-docker-proxy.socket &&
		grep -qx MACHINATOR_AGENT_DOCKER= $env_file"
	undo_install
else
	log "SKIP: $MACHINE has no Docker, so the --docker-proxy install cases did not run"
fi

# A machine without pkaction is one of the cases, not a failure of this script.
polkit=$(orb run -m "$MACHINE" pkaction --version 2>/dev/null | awk '{ print $NF }' || true)
acting="$watch --docker none --act-units cron.service"
rule=/etc/polkit-1/rules.d/49-$WATCHER.rules
case $polkit in
'' | 0.[0-9] | 0.[0-9][0-9] | 0.10[0-5])
	log "asserting --act-units is refused on polkit '$polkit'..."
	refused 1 "--act-units needs polkit 0.106 or later" "$acting"
	;;
*)
	log "asserting --act-units on polkit $polkit..."
	check "act-units: installs" bash -c "$base $acting --no-start"
	check "act-units: the rule is 0644 root and names the unit" bash -c \
		"[ \"\$(stat -c '%U:%G %a' $rule)\" = 'root:root 644' ] && grep -qF '[\"cron.service\"]' $rule"
	check "act-units: the agent gets the same list" grep -qx MACHINATOR_AGENT_ACT_UNITS=cron.service $env_file
	check "act-units: an install without the flag removes the rule" bash -c \
		"$base $watch --docker none --no-start && ! test -e $rule"
	;;
esac

log ""
log "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
