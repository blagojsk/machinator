#!/bin/sh
# Runs resolve_agent_token from install.sh under set -eu: which token an agent install writes, that one with none to
# write is refused, and that no case prints a token.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() {
	echo "install_token_test: $1" >&2
	exit 1
}

{
	echo 'set -eu'
	echo 'PROG=install.sh'
	for f in die usage usage_die read_env_file resolve_agent_token; do
		sed -n "/^$f() {/,/^}/p" "$here/install.sh"
	done
	cat <<'RUN'
# run.sh RESULT CONFIG_DIR TOKEN NO_START [ENV_FILE]
token=$3
github_token=""
[ -z "${5:-}" ] || read_env_file "$5"
resolve_agent_token "$2" "$token" "$4"
printf '%s' "$token" >"$1"
RUN
} >"$work/run.sh"

kept='kept-sentinel-token-51c9'
given='given-sentinel-token-a27e'
gh='gh-sentinel-token-90bd'

printf 'MACHINATOR_GITHUB_TOKEN=%s\n' "$gh" >"$work/github-only.env"

mkdir "$work/none" "$work/held" "$work/empty" "$work/crlf" "$work/twice"
printf 'MACHINATOR_HUB_URL=https://hub.example.com\nMACHINATOR_AGENT_TOKEN=%s\n' "$kept" >"$work/held/agent.env"
printf 'MACHINATOR_AGENT_TOKEN=\n' >"$work/empty/agent.env"
printf 'MACHINATOR_AGENT_TOKEN=%s\r\n' "$kept" >"$work/crlf/agent.env"
printf 'MACHINATOR_AGENT_TOKEN=old\nMACHINATOR_AGENT_TOKEN=%s\n' "$kept" >"$work/twice/agent.env"

n=0
# NAME|CONFIG_DIR|TOKEN|NO_START|ENV_FILE|STATUS|WANT
while IFS='|' read -r name dir token no_start env_file want_status want; do
	n=$((n + 1))
	result="$work/result-$n"
	status=0
	sh "$work/run.sh" "$result" "$work/$dir" "$token" "$no_start" "${env_file:+$work/$env_file}" \
		>"$work/out" 2>"$work/err" || status=$?
	[ "$status" -eq "$want_status" ] || fail "$name: exit $status, want $want_status: $(cat "$work/err")"
	for secret in "$kept" "$given" "$gh"; do
		! grep -q "$secret" "$work/out" "$work/err" || fail "$name: a token was printed"
	done
	if [ "$want_status" -eq 0 ]; then
		[ "$(cat "$result")" = "$want" ] || fail "$name: the wrong token was chosen"
	else
		[ ! -f "$result" ] || fail "$name: went on after the refusal"
		msg="install.sh: no agent token: give --token or MACHINATOR_AGENT_TOKEN in --env-file; $work/$dir/agent.env"
		[ "$(head -n 1 "$work/err")" = "$msg holds none" ] || fail "$name: stderr was $(cat "$work/err")"
	fi
done <<ROWS
a token given|none|$given|||0|$given
a given token beats a held one|held|$given|||0|$given
a token kept from the file|held||||0|$kept
a kept token without its carriage return|crlf||||0|$kept
the last assignment in the file|twice||||0|$kept
kept with --no-start|held||1||0|$kept
no file, --no-start|none||1||0|
no file|none||||2|
an empty value|empty||||2|
an empty value, --no-start|empty||1||0|
an --env-file with the GitHub token alone|held|||github-only.env|0|$kept
an --env-file with the GitHub token alone, no file|none|||github-only.env|2|
ROWS

# cmd_agent decides the token with this function, before the first thing it installs, and has no other check.
line() { grep -n "$1" "$here/install.sh" | head -n 1 | cut -d: -f1; }
resolved=$(line '^	resolve_agent_token "\$config_dir" "\$token" "\$no_start"$')
installed=$(line '^	install_binary "\$version" ')
[ -n "$resolved" ] && [ -n "$installed" ] && [ "$resolved" -lt "$installed" ] ||
	fail "cmd_agent must resolve the token before it installs anything"
! grep -q -- '--token or --env-file is required' "$here/install.sh" || fail "the old token check is still there"

echo "install_token: ok"
