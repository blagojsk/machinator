#!/bin/sh
# Runs install.sh's downloads and --env-file reading with recording curl and wget stubs: a GitHub token must reach
# the tool through its stdin (curl) or a 0600 config file that is gone afterwards (wget), never through an argument.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
sentinel="sentinel-gh-token-7f3a"

fail() {
	echo "install_fetch_test: $1" >&2
	exit 1
}

# tools links the programs the script under test needs, and nothing else, into a directory used as the whole PATH.
tools="$work/tools"
mkdir -p "$tools"
for t in sh mktemp rm grep sed head awk cat cp cut ls dirname basename tr uname mkdir chmod date; do
	p=$(command -v "$t") || fail "the host has no $t"
	# A program that is itself a script, such as a wrapper around rm, needs the host's own PATH for what it calls.
	if [ "$(head -c 2 "$p" | tr -d '\0')" = '#!' ]; then
		printf '#!/bin/sh\nPATH="%s" exec "%s" "$@"\n' "$PATH" "$p" >"$tools/$t"
		chmod +x "$tools/$t"
	else
		ln -s "$p" "$tools/$t"
	fi
done

with_curl="$work/with-curl"
mkdir -p "$with_curl" "$work/tmp"
cat >"$with_curl/curl" <<'STUB'
#!/bin/sh
printf '%s\n' "$@" >>"$STUB_LOG.curl.argv"
case " $* " in *" -K - "*) cat >>"$STUB_LOG.curl.stdin" ;; esac
while [ $# -gt 0 ]; do
	[ "$1" = "-o" ] && out=$2
	shift
done
echo body >"$out"
STUB

with_wget="$work/with-wget"
mkdir -p "$with_wget"
cat >"$with_wget/wget" <<'STUB'
#!/bin/sh
if [ "${1:-}" = "--help" ]; then
	if [ -n "${WGET_NO_CONFIG:-}" ]; then echo "busybox wget: no such option"; else echo "  --config=FILE"; fi
	exit 0
fi
printf '%s\n' "$@" >>"$STUB_LOG.wget.argv"
for a in "$@"; do
	case $a in
	--config=*)
		cfg=${a#--config=}
		cp "$cfg" "$STUB_LOG.wget.cfg"
		ls -l "$cfg" | cut -c1-10 >"$STUB_LOG.wget.mode"
		echo "$cfg" >"$STUB_LOG.wget.path"
		;;
	esac
done
[ -z "${WGET_FAIL:-}" ] || exit 4
while [ $# -gt 0 ]; do
	[ "$1" = "-O" ] && out=$2
	shift
done
echo '{"tag_name": "v1.2.3"}' >"$out"
STUB
chmod +x "$with_curl/curl" "$with_wget/wget"

# run NAME PATHDIRS SNIPPET runs SNIPPET with the install.sh functions loaded and PATH set to the tools and PATHDIRS.
run() {
	name=$1
	dirs=$2
	snippet=$3
	log="$work/log-$name"
	rm -f "$log".*
	{
		echo 'set -eu'
		echo 'PROG=install.sh; REPO=x/y; GITHUB_API=https://api.github.com/repos/x/y/releases/latest'
		for f in die have usage usage_die fetch check_gh_token wget_with_token fetch_asset resolve_version read_env_file; do
			sed -n "/^$f() {/,/^}/p" "$here/install.sh"
		done
		echo "$snippet"
	} >"$work/run-$name.sh"
	status=0
	PATH="$dirs:$tools" STUB_LOG="$log" TMPDIR="$work/tmp" "$tools/sh" "$work/run-$name.sh" \
		>"$log.out" 2>"$log.err" || status=$?
	return $status
}

no_sentinel() { # no_sentinel LOGPREFIX: no argv a stub recorded holds the token
	for f in "$1".curl.argv "$1".wget.argv; do
		[ ! -f "$f" ] || ! grep -q "$sentinel" "$f" || fail "$f holds the token"
	done
}

no_config_left() {
	if grep -rl "Authorization: token" "$work/tmp" 2>/dev/null | grep -q .; then
		fail "a file holding the token is left in the temporary directory"
	fi
}

# curl: the header reaches curl on standard input, never in an argument.
for call in "fetch https://api.github.com/x $work/dest-fetch $sentinel" \
	"fetch_asset 42 $work/dest-asset $sentinel"; do
	run curl "$with_curl" "$call" || fail "curl: $call failed: $(cat "$work/log-curl.err")"
	no_sentinel "$work/log-curl"
	grep -q "^header = \"Authorization: token $sentinel\"$" "$work/log-curl.curl.stdin" ||
		fail "curl did not read the header from its standard input"
	grep -qx -- '-K' "$work/log-curl.curl.argv" || fail "curl was not given -K"
done
grep -q 'Accept: application/octet-stream' "$work/log-curl.curl.argv" || fail "fetch_asset lost its Accept header"

# curl without a token: nothing on standard input.
run curl-plain "$with_curl" "fetch https://example.com/x $work/dest-plain \"\"" || fail "plain curl fetch failed"
[ ! -f "$work/log-curl-plain.curl.stdin" ] || fail "a fetch without a token gave curl a config"

# wget: the token is in a 0600 --config file that exists while wget runs and is gone after.
for call in "fetch https://api.github.com/x $work/dest-fetch $sentinel" \
	"fetch_asset 42 $work/dest-asset $sentinel"; do
	run wget "$with_wget" "$call" || fail "wget: $call failed: $(cat "$work/log-wget.err")"
	no_sentinel "$work/log-wget"
	grep -q '^--config=' "$work/log-wget.wget.argv" || fail "wget was not called with --config"
	grep -qx "header = Authorization: token $sentinel" "$work/log-wget.wget.cfg" || fail "the config lacked the header"
	[ "$(cat "$work/log-wget.wget.mode")" = "-rw-------" ] || fail "the config was not mode 0600"
	[ ! -e "$(cat "$work/log-wget.wget.path")" ] || fail "the config is left after wget returned"
	no_config_left
done
grep -qx 'header = Accept: application/octet-stream' "$work/log-wget.wget.cfg" ||
	fail "fetch_asset lost its Accept header"

# a wget that fails: the install fails, wget ran with --config while the file existed, and no config is left.
for call in 'v=$(resolve_version "" "" "'$sentinel'"); echo reached' \
	"fetch_asset 42 $work/dest-asset $sentinel; echo reached"; do
	if WGET_FAIL=1 run wget-fail "$with_wget" "$call"; then
		grep -q reached "$work/log-wget-fail.out" && fail "a failing wget did not stop the install: $call"
	fi
	grep -q '^--config=' "$work/log-wget-fail.wget.argv" || fail "the failing wget was not called with --config"
	grep -qx "header = Authorization: token $sentinel" "$work/log-wget-fail.wget.cfg" ||
		fail "the config did not exist while wget ran"
	[ ! -e "$(cat "$work/log-wget-fail.wget.path")" ] || fail "the config is left after wget failed"
	no_sentinel "$work/log-wget-fail"
	no_config_left
done

# refusals: a wget without --config, and a token with a quote, a backslash or whitespace, in both tools.
if WGET_NO_CONFIG=1 run no-config "$with_wget" "fetch https://api.github.com/x $work/d $sentinel"; then
	fail "a token was accepted with a wget that has no --config"
fi
[ ! -f "$work/log-no-config.wget.argv" ] || fail "wget downloaded though it cannot keep the token off its argv"
grep -q 'install curl' "$work/log-no-config.err" || fail "the refusal does not ask for curl"
# The quotes and backslashes are the token's literal content, which the fetch must refuse.
# shellcheck disable=SC2089,SC2090
for bad in 'a"b' "a'b" 'a\b' 'a b' "a	b"; do
	for dirs in "$with_curl" "$with_wget"; do
		TOK=$bad
		export TOK
		if run bad "$dirs" "fetch https://api.github.com/x $work/d \"\$TOK\""; then
			fail "a token holding a quote, backslash or whitespace was accepted: $bad"
		fi
		unset TOK
		[ ! -f "$work/log-bad.curl.argv" ] && [ ! -f "$work/log-bad.wget.argv" ] || fail "a refused token reached a tool"
	done
done

# --env-file: read, never sourced, only the two names.
envf="$work/agent.env"
printf '# a comment\n\nMACHINATOR_AGENT_TOKEN=$(touch %s/pwned)\r\nMACHINATOR_GITHUB_TOKEN=gh=1 2\n' "$work" >"$envf"
snippet='token=""; github_token=""; read_env_file "'"$envf"'"; printf "[%s][%s]" "$token" "$github_token"'
run envfile "$tools" "$snippet" ||
	fail "env-file: a good file was refused: $(cat "$work/log-envfile.err")"
want="[\$(touch $work/pwned)][gh=1 2]"
[ "$(cat "$work/log-envfile.out")" = "$want" ] || fail "env-file read $(cat "$work/log-envfile.out"), want $want"
[ ! -e "$work/pwned" ] || fail "the env-file was sourced"

printf 'MACHINATOR_AGENT_TOKEN=%s\nPATH=/evil\n' "$sentinel" >"$work/bad.env"
for row in "bad.env:--env-file line 2" "missing.env:is not a file"; do
	file=${row%%:*}
	want=${row#*:}
	status=0
	"$tools/sh" "$here/install.sh" agent --hub https://hub.example.com --env-file "$work/$file" \
		>"$work/out" 2>"$work/err" || status=$?
	[ "$status" -ne 0 ] || fail "--env-file $file was accepted"
	grep -q -- "$want" "$work/err" || fail "--env-file $file: stderr was $(cat "$work/err"), want $want"
	! grep -q "$sentinel" "$work/err" || fail "--env-file $file: stderr holds the token"
done
status=0
"$tools/sh" "$here/install.sh" agent --hub https://hub.example.com --env-file "$envf" --token x \
	>"$work/out" 2>"$work/err" || status=$?
[ "$status" -eq 2 ] && grep -q 'cannot be used together' "$work/err" || fail "--env-file with --token was not refused"

# A hub that refuses or drops the first connections is waited for: curl's failure must not end the installer.
starting="$work/starting"
mkdir -p "$starting"
cat >"$starting/curl" <<'STUB'
#!/bin/sh
echo x >>"$STUB_LOG"
case $(grep -c x "$STUB_LOG") in
1) printf 000; exit 7 ;;
2) printf 000; exit 52 ;;
*) printf 200 ;;
esac
STUB
printf '#!/bin/sh\n' >"$starting/sleep"
chmod +x "$starting/curl" "$starting/sleep"
{
	echo 'set -eu'
	sed -n '/^die() {/,/^}/p; /^have() {/p; /^http_status() {/,/^}/p; /^wait_for_hub() {/,/^}/p' "$here/install.sh"
	echo 'wait_for_hub 127.0.0.1:8080'
	echo 'echo up'
} >"$work/wait.sh"
got=$(STUB_LOG="$work/polls" PATH="$starting:$tools" PROG=t "$tools/sh" "$work/wait.sh" 2>&1) || true
[ "$got" = up ] || fail "waiting for a hub that is still starting ended the installer: $got"

# One that never answers ends the wait after 60 seconds by the clock, which each look here moves on by 20.
silent="$work/silent"
mkdir -p "$silent"
printf '#!/bin/sh\necho x >>"$STUB_LOG"\nprintf 000\nexit 28\n' >"$silent/curl"
printf '#!/bin/sh\necho $(($(grep -c x "$STUB_LOG") * 20))\n' >"$silent/date"
cp "$starting/sleep" "$silent/sleep"
chmod +x "$silent/curl" "$silent/date"
: >"$work/looks"
status=0
got=$(STUB_LOG="$work/looks" PATH="$silent:$tools" PROG=t "$tools/sh" "$work/wait.sh" 2>&1) || status=$?
[ "$status" -eq 1 ] && [ "$got" = "t: hub did not answer http://127.0.0.1:8080/version within 60s" ] ||
	fail "a hub that never answers: exit $status, $got"
[ "$(grep -c x "$work/looks")" -eq 3 ] || fail "a hub that never answers was not given up on after 60 seconds"

# Without curl one look is one try: wget by itself tries a silent address 20 times.
once="$work/once"
mkdir -p "$once"
printf '#!/bin/sh\necho "$*" >"$STUB_LOG"\necho "  HTTP/1.1 200 OK"\n' >"$once/wget"
chmod +x "$once/wget"
got=$(STUB_LOG="$work/look" PATH="$once:$tools" PROG=t "$tools/sh" "$work/wait.sh" 2>&1) || true
[ "$got" = up ] || fail "waiting for the hub with wget: $got"
grep -q -- '^-t 1 -T 3 ' "$work/look" || fail "one look with wget is not one try of 3 seconds: $(cat "$work/look")"

echo "install_fetch: ok"
