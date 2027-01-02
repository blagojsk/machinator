# shellcheck shell=sh
# Sourced by the installer's tests.

# link_tools DIR NAME... puts the named programs, and nothing else, into DIR, to be used as a whole PATH.
link_tools() {
	dir=$1
	shift
	printf '%s' "$PATH" >"$dir/.host-path"
	for t in "$@"; do
		p=$(command -v "$t") || fail "the host has no $t"
		# A program that is itself a script, such as a wrapper around rm, needs the host's own PATH for what it calls.
		# sh is always linked: given that PATH, it would hand the host's programs to the script under test.
		if [ "$t" != sh ] && [ "$(head -c 2 "$p" | tr -d '\0')" = '#!' ]; then
			printf '#!/bin/sh\nPATH=$(/bin/cat "%s") exec "%s" "$@"\n' "$dir/.host-path" "$p" >"$dir/$t"
			chmod +x "$dir/$t"
		else
			ln -s "$p" "$dir/$t"
		fi
	done
}
