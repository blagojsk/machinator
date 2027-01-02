# shellcheck shell=sh
# Sourced by the installer's tests.

# quote TEXT prints TEXT as one single-quoted word of sh.
quote() {
	printf "'%s'" "$(printf '%s\n' "$1" | sed "s/'/'\\\\''/g")"
}

# link_tools DIR NAME... puts the named programs, and nothing else, into DIR, to be used as a whole PATH.
link_tools() {
	dir=$1
	shift
	for t in "$@"; do
		p=$(command -v "$t") || fail "the host has no $t"
		# A program that is itself a script, such as a wrapper around rm, needs the host's own PATH for what it calls.
		# sh is always linked: given that PATH, it would hand the host's programs to the script under test.
		if [ "$t" != sh ] && [ "$(head -c 2 "$p" | tr -d '\0')" = '#!' ]; then
			printf '#!/bin/sh\nPATH=%s exec %s "$@"\n' "$(quote "$PATH")" "$(quote "$p")" >"$dir/$t"
			chmod +x "$dir/$t"
		else
			ln -s "$p" "$dir/$t"
		fi
	done
}
