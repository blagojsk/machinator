#!/bin/sh
# Makes the reference module matrices for internal/qr's tests, once, on a
# developer's machine. Run it from this directory: sh gen.sh
#
# The reference encoder is qrencode (libqrencode), Homebrew, version recorded in
# REFERENCE. It is not a dependency of the module and the tests never run it.
#
# For each case in cases.tsv (name, minimum version, input; a "+<tab>" line continues
# the input above it) it runs
#
#   qrencode -t ASCII -l M -8 -m 0 [-v N] -- <input>
#
# -l M is level M, -8 is byte mode for the whole input, -m 0 is no quiet zone and
# -v N forces version N (0 in cases.tsv leaves qrencode to choose, no -v). ASCII
# draws a module as two characters, "##" dark and two spaces light; this script
# turns them into one character, "#" and ".", so a matrix is one line per row.
# The result is <name>.txt next to cases.tsv.
set -eu

command -v qrencode >/dev/null || { echo "qrencode not found" >&2; exit 1; }
qrencode --version 2>&1 | head -1 > REFERENCE

awk -F '\t' -v OFS='\t' '
	/^#/ || /^$/ { next }
	$1 == "+" { input = input $2; next }
	{ if (name != "") print name, version, input; name = $1; version = $2; input = $3 }
	END { if (name != "") print name, version, input }
' cases.tsv | while IFS="$(printf '\t')" read -r name version input; do
	if [ "$version" = 0 ]; then
		qrencode -t ASCII -l M -8 -m 0 -- "$input"
	else
		qrencode -t ASCII -l M -8 -m 0 -v "$version" -- "$input"
	fi | sed -e 's/##/#/g' -e 's/  /./g' > "$name.txt"
done
