#!/bin/sh
# Runs the parts of install.sh a --user, --docker-proxy or --act-units install is made of: the files it writes, into
# a scratch directory, its refusals, through the real script and with stubbed host tools, and what it never calls.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() {
	echo "install_unit_test: $1" >&2
	exit 1
}

# tools links the programs the functions need, and nothing else, so no host useradd or pkaction is ever reached.
tools="$work/tools"
stubs="$work/stubs"
mkdir -p "$tools" "$stubs"
for t in sh sed grep awk cat tr rm chmod ls; do
	p=$(command -v "$t") || fail "the host has no $t"
	ln -s "$p" "$tools/$t"
done

calls="$work/calls"
: >"$calls"
# stub NAME BODY writes a tool that records how it was called, then runs BODY.
stub() {
	printf '#!/bin/sh\necho "%s $*" >>"%s"\n%s\n' "$1" "$calls" "$2" >"$stubs/$1"
	chmod +x "$stubs/$1"
}
stub systemctl 'case $1 in is-active) exit "${STUB_ACTIVE:-3}" ;; esac'
stub chown ''
for t in usermod gpasswd adduser addgroup; do
	stub "$t" 'exit 97'
done

{
	echo 'set -eu'
	echo 'PROG=install.sh'
	for f in die have polkit_at_least_106 check_service_user preflight_watched create_service_user write_agent_env \
		write_polkit_rule write_proxy_units remove_proxy_units remove_polkit_rules write_watched_files settle_proxy \
		warn_deploy_tools start_agent write_agent_unit; do
		sed -n "/^$f() {/,/^}/p" "$here/install.sh"
	done
	echo '"$@"'
} >"$work/fn.sh"

# fn FUNCTION ARGS... runs one function of install.sh with the stubs as its host.
fn() { PATH="$stubs:$tools" "$tools/sh" "$work/fn.sh" "$@"; }

mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }

# ---------------------------------------------------------- the agent unit --

shipped="$here/machinator-agent.service"
unit_dir="$work/unit"
unit="$unit_dir/machinator-agent.service"
mkdir "$unit_dir"

fn write_agent_unit /usr/local/bin /etc/machinator "" "" "" "$unit_dir"
cmp -s "$shipped" "$unit" || fail "without --user the unit is not deploy/machinator-agent.service byte for byte"

for choice in none proxy; do
	proxy=""
	paths="/run/dbus/system_bus_socket"
	if [ "$choice" = proxy ]; then
		proxy=1
		paths="$paths -/run/machinator-docker-proxy.sock"
	fi
	fn write_agent_unit /usr/local/bin /etc/machinator 1 watcher "$proxy" "$unit_dir"
	for want in User=watcher Group=watcher SupplementaryGroups=systemd-journal "ReadWritePaths=$paths" \
		StateDirectory=watcher NoNewPrivileges=true ProtectSystem=strict ProtectHome=true PrivateTmp=true; do
		[ "$(grep -cxF -- "$want" "$unit")" -eq 1 ] || fail "--docker $choice: the unit lacks $want"
	done
	for never in root 'docker\.service' '/var/run/docker\.sock'; do
		! grep -q "$never" "$unit" || fail "--docker $choice: the unit names $never"
	done
	[ "$(grep -c '^ReadWritePaths=' "$unit")" -eq 1 ] || fail "--docker $choice: two ReadWritePaths lines"
	! grep -qE '^(AmbientCapabilities|CapabilityBoundingSet)=' "$unit" || fail "--docker $choice: a capability"
	after=$(grep '^After=' "$unit" | tr '\n' ' ')
	want_after="After=network-online.target "
	[ -z "$proxy" ] || want_after="${want_after}After=machinator-docker-proxy.socket "
	[ "$after" = "$want_after" ] || fail "--docker $choice: the unit is ordered $after"
done

fn write_agent_unit /opt/m /etc/m 1 watcher "" "$unit_dir"
grep -qx 'ExecStart=/opt/m/machinator agent' "$unit" || fail "--user drops --bin-dir"
grep -qx 'EnvironmentFile=/etc/m/agent.env' "$unit" || fail "--user drops --config-dir"
grep -qx '# Put MACHINATOR_HUB_URL and MACHINATOR_AGENT_TOKEN in /etc/m/agent.env, mode 0640.' "$unit" ||
	fail "--user keeps a comment that gives the wrong mode"

# --------------------------------------------------------------- agent.env --

# write_env USER PROXY DOCKER UNITS TIMERS CERTS MONITOR ACT runs write_agent_env, over the settings cmd_agent
# holds, into a directory of its own, env_dir.
envs=0
write_env() {
	{
		echo 'set -eu'
		sed -n '/^write_agent_env() {/,/^}/p' "$here/install.sh"
		echo 'hub_url=https://hub.example.com; token=tkn; interval=10s'
		echo 'docker_proxy=$3; docker_sock=$4; units=$5; timers=$6; certs=$7; monitor_only=$8; act_units=$9'
		echo 'write_agent_env "$1" "$2"'
	} >"$work/env.sh"
	envs=$((envs + 1))
	env_dir="$work/env-$envs"
	mkdir "$env_dir"
	: >"$calls"
	PATH="$stubs:$tools" "$tools/sh" "$work/env.sh" "$env_dir" "$@"
}

common='MACHINATOR_HUB_URL=https://hub.example.com
MACHINATOR_AGENT_TOKEN=tkn
MACHINATOR_AGENT_INTERVAL=10s'

# check_env MODE OWNER WANT: the file, its mode and the one chown that was made.
check_env() {
	[ "$(cat "$env_dir/agent.env")" = "$3" ] || fail "agent.env is: $(cat "$env_dir/agent.env")"
	[ "$(mode "$env_dir/agent.env")" = "$1" ] || fail "agent.env is mode $(mode "$env_dir/agent.env"), want $1"
	[ "$(cat "$calls")" = "chown $2 $env_dir/agent.env" ] || fail "agent.env was not given to $2"
}

write_env "" "" /var/run/docker.sock "" "" "" "" ""
check_env 600 root:root "$common
MACHINATOR_AGENT_DOCKER=/var/run/docker.sock"

write_env "" "" "" "shop*.service" shop-backup.timer=26h shop.example.com 1 ""
check_env 600 root:root "$common
MACHINATOR_AGENT_DOCKER=
MACHINATOR_AGENT_UNITS=shop*.service
MACHINATOR_AGENT_TIMERS=shop-backup.timer=26h
MACHINATOR_AGENT_CERTS=shop.example.com
MACHINATOR_AGENT_MONITOR_ONLY=true"

write_env watcher "" "" "" "" "" 1 shop.service
check_env 640 root:watcher "$common
MACHINATOR_AGENT_DOCKER=
MACHINATOR_AGENT_MONITOR_ONLY=true
MACHINATOR_AGENT_ACT_UNITS=shop.service
MACHINATOR_AGENT_STATE_DIR=/var/lib/watcher"

write_env watcher 1 /var/run/docker.sock "" "" "" 1 ""
check_env 640 root:watcher "$common
MACHINATOR_AGENT_DOCKER=/run/machinator-docker-proxy.sock
MACHINATOR_AGENT_DOCKER_READ_ONLY=true
MACHINATOR_AGENT_MONITOR_ONLY=true
MACHINATOR_AGENT_STATE_DIR=/var/lib/watcher"

# ------------------------------------- the polkit rule and the proxy units --

units_dir="$work/systemd"
rules_dir="$work/rules.d"
mkdir "$units_dir" "$rules_dir"
rule="$rules_dir/49-watcher.rules"

: >"$calls"
fn write_watched_files /opt/m watcher 1 shop.service,shop-worker@1.service "$units_dir" "$rules_dir"

cat >"$work/rule.want" <<'RULE'
// Written by machinator install.sh: watcher may start, stop and restart these units.
polkit.addRule(function(action, subject) {
	if (action.id == "org.freedesktop.systemd1.manage-units" && subject.user == "watcher" &&
		["shop.service", "shop-worker@1.service"].indexOf(action.lookup("unit")) >= 0 &&
		["start", "stop", "restart"].indexOf(action.lookup("verb")) >= 0) {
		return polkit.Result.YES;
	}
});
RULE
[ "$(cat "$rule")" = "$(cat "$work/rule.want")" ] || fail "the polkit rule is: $(cat "$rule")"
[ "$(mode "$rule")" = 644 ] || fail "the polkit rule is not mode 644"

# The proxy units are the text of the agent spec, NAME and BIN filled in.
spec="$here/../openspec/specs/agent/spec.md"
for kind in socket service; do
	awk -v first="# machinator-docker-proxy.$kind" '
		/^```ini$/ { fence = 1; take = 0; next }
		/^```$/ { fence = 0; take = 0; next }
		fence == 1 { take = ($0 == first); fence = 2 }
		take
	' "$spec" | sed 's|NAME|watcher|g; s|BIN|/opt/m|g' >"$work/$kind.want"
	[ -s "$work/$kind.want" ] || fail "the spec holds no machinator-docker-proxy.$kind"
	file="$units_dir/machinator-docker-proxy.$kind"
	[ "$(cksum <"$file")" = "$(cksum <"$work/$kind.want")" ] ||
		fail "machinator-docker-proxy.$kind differs from the spec: $(cat "$file")"
	[ "$(mode "$file")" = 644 ] || fail "machinator-docker-proxy.$kind is not mode 644"
	grep -q "^chown root:root .*$file" "$calls" || fail "machinator-docker-proxy.$kind was not given to root"
done
! grep -q '^systemctl' "$calls" || fail "writing the proxy called: $(grep '^systemctl' "$calls")"

# An install without the flags removes the rule and both units, stopped and disabled first, socket before service.
: >"$calls"
fn write_watched_files /opt/m watcher "" "" "$units_dir" "$rules_dir"
[ ! -e "$rule" ] || fail "an install without --act-units left the polkit rule"
[ ! -e "$units_dir/machinator-docker-proxy.socket" ] && [ ! -e "$units_dir/machinator-docker-proxy.service" ] ||
	fail "an install without --docker-proxy left a proxy unit"
[ "$(cat "$calls")" = "systemctl disable --now machinator-docker-proxy.socket
systemctl disable --now machinator-docker-proxy.service" ] || fail "the proxy was removed with: $(cat "$calls")"

: >"$calls"
fn write_watched_files /opt/m watcher "" "" "$units_dir" "$rules_dir"
[ ! -s "$calls" ] || fail "with no proxy units there was still a call: $(cat "$calls")"

# A rule of another user goes with every later install, one without --user among them; a rule somebody else wrote stays.
for now in "watcher:shop.service" "watcher:" ":"; do
	fn write_polkit_rule former shop.service "$rules_dir"
	echo '// ours' >"$rules_dir/49-ours.rules"
	fn write_watched_files /opt/m "${now%%:*}" "" "${now#*:}" "$units_dir" "$rules_dir"
	left=$(cd "$rules_dir" && echo *)
	want="49-ours.rules"
	[ -z "${now#*:}" ] || want="49-ours.rules 49-watcher.rules"
	[ "$left" = "$want" ] || fail "an install as '$now' left the rules $left, want $want"
done
rm -f "$rules_dir/49-ours.rules"

# A proxy that is on is restarted when its units changed, since its socket keeps the group it was opened for.
settle() {
	: >"$calls"
	STUB_ACTIVE=$1
	export STUB_ACTIVE
	fn settle_proxy "$2" >"$work/out"
	unset STUB_ACTIVE
	[ "$(sed 1d "$calls")" = "$3" ] || fail "settle_proxy '$2', socket $1, called: $(cat "$calls")"
	grep -q "$4" "$work/out" || fail "settle_proxy '$2', socket $1, said: $(cat "$work/out")"
}
settle 3 1 "" 'was not enabled or started'
settle 0 1 "systemctl restart machinator-docker-proxy.socket" 'was restarted with its new units'
settle 0 "" "" 'was left running'
changed() {
	{ sed '$d' "$work/fn.sh"; echo 'write_proxy_units "$@"; echo "changed:$proxy_changed"'; } >"$work/changed.sh"
	PATH="$stubs:$tools" "$tools/sh" "$work/changed.sh" "$@"
}
[ "$(changed /opt/m watcher "$units_dir")" = changed:1 ] || fail "new proxy units are not taken as changed"
[ "$(changed /opt/m watcher "$units_dir")" = changed: ] || fail "the same proxy units are taken as changed"
[ "$(changed /opt/m other "$units_dir")" = changed:1 ] || fail "a proxy for another user is not taken as changed"
rm -f "$units_dir"/machinator-docker-proxy.*

# This host has neither git nor docker: a deploying agent is told, one that only monitors is not.
[ "$(fn warn_deploy_tools "" | grep -c '^warning: .*deploys will fail')" -eq 2 ] ||
	fail "missing deploy tools went unsaid"
[ -z "$(fn warn_deploy_tools 1)" ] || fail "a monitor-only install warned about deploy tools"
grep -q '^	warn_deploy_tools "\$monitor_only"$' "$here/install.sh" || fail "cmd_agent must pass --monitor-only on"

# ------------------------------------------------------------ --no-start --

: >"$calls"
fn start_agent 1
[ ! -s "$calls" ] || fail "--no-start called: $(cat "$calls")"
: >"$calls"
# A VAR=value before a function call outlasts it in a POSIX shell, so every STUB_ setting is unset again.
STUB_ACTIVE=0 fn start_agent ""
unset STUB_ACTIVE
grep -qx 'systemctl restart machinator-agent' "$calls" || fail "an active agent was not restarted"
: >"$calls"
fn start_agent ""
grep -qx 'systemctl enable --now machinator-agent' "$calls" || fail "an inactive agent was not enabled"

# ------------------------------------------------- the flags, refused with 2 --

# run_script runs the real script into directories of its own, with a source that does not exist, so that a missing
# refusal can install nothing anywhere.
runs=0
run_script() {
	runs=$((runs + 1))
	into="$work/run-$runs"
	status=0
	sh "$here/install.sh" agent --hub https://hub.example.com --token t --version v0 --source "$work/no-release" \
		--bin-dir "$into/bin" --config-dir "$into/conf" "$@" >"$work/out" 2>"$work/err" || status=$?
}
refuse() {
	want=$1
	shift
	run_script "$@"
	[ "$status" -eq 2 ] || fail "$*: exit $status, want 2: $(head -n 1 "$work/err")"
	[ "$(head -n 1 "$work/err")" = "install.sh: $want" ] || fail "$*: said $(head -n 1 "$work/err")"
	[ ! -e "$into" ] || fail "$*: something was written"
}

socket_refusal='--user takes --docker none or --docker-proxy'
glob_refusal='--act-units takes comma-separated unit names ending in .service, with no glob'
name_refusal='--user must be a user name of a-z, 0-9, _ and -, at most 32 characters'
refuse '--user needs --monitor-only' --user watcher --docker none
refuse '--user needs --monitor-only' --user watcher --docker-proxy
refuse '--user needs --docker none or --docker-proxy' --user watcher --monitor-only
refuse '--user needs --monitor-only and --docker none or --docker-proxy' --user watcher
refuse "$socket_refusal" --user watcher --monitor-only --docker /var/run/docker.sock
refuse "$socket_refusal" --user watcher --monitor-only --docker /run/machinator-docker-proxy.sock
refuse "$socket_refusal" --user watcher --monitor-only --docker ""
refuse "$socket_refusal" --user watcher --monitor-only --docker-proxy --docker /var/run/docker.sock
refuse '--docker-proxy cannot be given with --docker' --user watcher --monitor-only --docker-proxy --docker none
refuse '--docker-proxy needs --user' --docker-proxy --monitor-only
refuse '--docker-proxy needs --user' --docker-proxy --docker none
refuse '--docker-proxy needs --user' --docker-proxy --docker /var/run/docker.sock
refuse '--act-units needs --user' --act-units shop.service --monitor-only
refuse '--user requires a value' --user "" --monitor-only --docker none
refuse '--user must not be root' --user root --monitor-only --docker none
refuse '--user must not be docker' --user docker --monitor-only --docker none
refuse '--user must not be machinator-docker-proxy' --user machinator-docker-proxy --monitor-only --docker-proxy
for bad in 'a b' 'A' '-x' '1x' 'a|b' 'a"b' "a'b" '../x' 'abcdefghijklmnopqrstuvwxyz0123456'; do
	refuse "$name_refusal" --user "$bad" --monitor-only --docker none
done
for bad in 'shop*.service' 'shop?.service' 'shop[1].service' shop.timer shop .service '-shop.service' \
	'a.service,,b.service' 'a.service,' ',a.service' 'a.service,b.timer'; do
	refuse "$glob_refusal" --user watcher --monitor-only --docker none --act-units "$bad"
done
# The values are literal: each holds a character systemd or the unit's substitution would read otherwise.
# shellcheck disable=SC2016
for bad in 'a b.service' 'a"b.service' 'a$b.service' 'a\b.service'; do
	refuse '--act-units must not hold whitespace, a quote, a backslash or $' \
		--user watcher --monitor-only --docker none --act-units "$bad"
done

# Good flags get past every one of those refusals, to the next one: this is not a root shell.
if [ "$(id -u)" -ne 0 ]; then
	for good in "--docker none" "--docker-proxy" "--docker-proxy --act-units a.service,b@1.service"; do
		# shellcheck disable=SC2086
		run_script --user machinator-agent --monitor-only $good
		[ "$status" -eq 1 ] && grep -qx 'install.sh: must be run as root' "$work/err" ||
			fail "$good: exit $status: $(head -n 1 "$work/err")"
	done
fi

# ------------------------------------------- the host's refusals, with 1 --

root="$work/root"
mkdir -p "$root/var/run" "$root/etc/polkit-1/rules.d" "$work/nosock/etc/polkit-1/rules.d" "$work/norules/var/run"
# A unix socket's path is short, so each is bound from inside its directory.
for d in "$root/var/run" "$work/norules/var/run"; do
	(cd "$d" && perl -MIO::Socket::UNIX -e 'IO::Socket::UNIX->new(Local => "docker.sock", Listen => 1) or die')
done

# A host with the users STUB_USERS and the groups STUB_GROUPS, root's uid for STUB_ROOT_USER, and STUB_MEMBERSHIP
# for id -nG.
stub id 'case $1 in
-u) case " ${STUB_ROOT_USER:-} " in *" $2 "*) echo 0 ;; *) echo 998 ;; esac ;;
-nG) echo "$2${STUB_MEMBERSHIP:+ $STUB_MEMBERSHIP}" ;;
*) case " ${STUB_USERS:-} " in *" $1 "*) ;; *) exit 1 ;; esac ;;
esac'
stub getent 'case " ${STUB_GROUPS-docker} " in *" $2 "*) echo "$2:x:998:" ;; *) exit 2 ;; esac'
stub useradd ''
stub pkaction 'echo "pkaction version ${STUB_POLKIT:-124}"'

# preflight WANT USER PROXY ACT_UNITS ROOT expects WANT on stderr and exit 1, or success when WANT is empty.
preflight() {
	want=$1
	shift
	: >"$calls"
	status=0
	fn preflight_watched "$@" >"$work/out" 2>"$work/err" || status=$?
	if [ -z "$want" ]; then
		[ "$status" -eq 0 ] || fail "preflight $*: $(cat "$work/err")"
	else
		[ "$status" -eq 1 ] || fail "preflight $*: exit $status, want 1 ($want)"
		[ "$(cat "$work/err")" = "install.sh: $want" ] || fail "preflight $*: said $(cat "$work/err")"
	fi
	! grep -qE '^(useradd|systemctl|chown) ' "$calls" || fail "preflight $* changed the host"
	unset STUB_USERS STUB_GROUPS STUB_ROOT_USER STUB_MEMBERSHIP STUB_POLKIT
}

old='--act-units needs polkit 0.106 or later'
preflight "" watcher 1 shop.service "$root"
STUB_GROUPS="" preflight "" watcher "" "" "$work/nosock"
STUB_GROUPS="" preflight '--docker-proxy needs Docker: no group docker' watcher 1 "" "$root"
preflight '--docker-proxy needs Docker: no socket /var/run/docker.sock' watcher 1 "" "$work/nosock"
preflight "$old" watcher "" shop.service "$work/norules"
for v in 0.105 0.99 0.9 none unknown 0.x; do
	STUB_POLKIT=$v preflight "$old" watcher "" shop.service "$root"
done
for v in 0.106 0.120 1.0 121 126; do
	STUB_POLKIT=$v preflight "" watcher "" shop.service "$root"
done
mv "$stubs/pkaction" "$work/pkaction"
preflight "$old" watcher "" shop.service "$root"
mv "$work/pkaction" "$stubs/pkaction"

STUB_USERS=watcher STUB_GROUPS="docker watcher" preflight "" watcher 1 "" "$root"
for g in docker sudo "lxd adm"; do
	STUB_USERS=watcher STUB_GROUPS="docker watcher" STUB_MEMBERSHIP=$g \
		preflight "user watcher must be in its own group only, and is in: watcher $g" watcher "" "" "$root"
done
STUB_USERS=machinator-docker-proxy STUB_GROUPS="docker machinator-docker-proxy" STUB_MEMBERSHIP=docker preflight \
	'user machinator-docker-proxy must be in its own group only, and is in: machinator-docker-proxy docker' \
	watcher 1 "" "$root"
STUB_USERS=toor STUB_ROOT_USER=toor STUB_GROUPS=toor \
	preflight 'user toor has uid 0; give a user that is not root' toor "" "" "$root"
STUB_USERS=watcher preflight 'user watcher exists without a group watcher' watcher "" "" "$root"
STUB_GROUPS="docker watcher" preflight 'a group watcher exists without a user watcher' watcher "" "" "$root"
STUB_GROUPS="docker machinator-docker-proxy" \
	preflight 'a group machinator-docker-proxy exists without a user machinator-docker-proxy' watcher 1 "" "$root"
# An existing state directory is the unit's own, or refused: systemd would hand it over with all that is in it.
owner=$(id -un)
mkdir -p "$work/state/var/lib/$owner" "$work/state/var/lib/watcher"
ln -s /nonexistent "$work/state/var/lib/linked"
STUB_USERS=$owner STUB_GROUPS=$owner preflight "" "$owner" "" "" "$work/state"
for n in watcher linked; do
	preflight "/var/lib/$n exists and is not $n's; give another user or remove it" "$n" "" "" "$work/state"
done
mv "$stubs/useradd" "$work/useradd"
preflight 'useradd is needed to create the user watcher' watcher "" "" "$root"
mv "$work/useradd" "$stubs/useradd"

# cmd_agent makes those refusals before the first thing it installs.
line() { grep -n "$1" "$here/install.sh" | head -n 1 | cut -d: -f1; }
checked=$(line '^	\[ -z "\$run_user" \] || preflight_watched "\$run_user" "\$docker_proxy" "\$act_units" ""$')
installed=$(line '^	install_binary "\$version" ')
[ -n "$checked" ] && [ -n "$installed" ] && [ "$checked" -lt "$installed" ] ||
	fail "cmd_agent must run preflight_watched before it installs anything"

# cmd_agent runs only as root, so the calls that hand its flags to the functions above are held to their text,
# each after the refusals and in this order.
after=$checked
for call in '^		create_service_user "\$run_user"$' \
	'^		\[ -z "\$docker_proxy" \] || create_service_user machinator-docker-proxy$' \
	'^	write_agent_env "\$config_dir" "\$run_user"$' \
	'^	write_agent_unit "\$bin_dir" "\$config_dir" "\$monitor_only" "\$run_user" "\$docker_proxy" /etc/systemd/system$' \
	'^	write_watched_files "\$bin_dir" "\$run_user" "\$docker_proxy" "\$act_units" \\$' \
	'^		/etc/systemd/system /etc/polkit-1/rules\.d$' \
	'^	systemctl daemon-reload$' \
	'^	\[ -z "\$docker_proxy" \] || settle_proxy "\$proxy_changed"$' \
	'^	start_agent "\$no_start"$'; do
	at=$(grep -n "$call" "$here/install.sh" | awk -F: -v after="$after" '$1 > after { print $1; exit }')
	[ -n "$at" ] || fail "cmd_agent lacks, or has out of order: $call"
	after=$at
done

# ------------------------------------------ the users, never in docker --

for user in watcher machinator-docker-proxy; do
	: >"$calls"
	fn create_service_user "$user" >/dev/null
	made=$(grep '^useradd ' "$calls")
	case $made in
	"useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin $user") ;;
	"useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /sbin/nologin $user") ;;
	*) fail "$user was created with: $made" ;;
	esac
done
: >"$calls"
STUB_USERS=watcher fn create_service_user watcher
unset STUB_USERS
! grep -q '^useradd ' "$calls" || fail "an existing user was created again"

! grep -qE '(^|[;&|[:space:]])(usermod|gpasswd|adduser|addgroup)[[:space:]]' "$here/install.sh" ||
	fail "install.sh changes a user's groups"
! grep -E '(^|[[:space:]])useradd ' "$here/install.sh" | grep -qE -- ' (-G|--groups)' ||
	fail "install.sh adds a user to another group"

echo "install_unit: ok"
