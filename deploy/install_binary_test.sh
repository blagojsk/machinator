#!/bin/sh
# Runs install_binary from install.sh under set -eu with a stubbed download, as cmd_hub calls it: no global bin_dir.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

mkdir "$work/rel"
printf '#!/bin/sh\n' >"$work/rel/machinator"
tar -C "$work/rel" -czf "$work/rel.tgz" machinator

{
	echo 'set -eu'
	echo 'die() { echo "$1" >&2; exit 1; }'
	echo "download_release() { cp \"$work/rel.tgz\" \"\$4/rel.tgz\"; echo rel.tgz; }"
	sed -n '/^install_binary() {/,/^}/p' "$here/install.sh"
	echo 'install_binary v0 amd64 src "" "$1"'
} >"$work/run.sh"

sh "$work/run.sh" "$work/bin"
[ -x "$work/bin/machinator" ] && [ -L "$work/bin/mach" ] || {
	echo "install_binary did not install into its directory argument" >&2
	exit 1
}

calls=$(grep -c '^	install_binary "\$version" "\$arch" "\$source" "\$github_token" [^ ]*$' "$here/install.sh")
[ "$calls" -eq 2 ] || {
	echo "cmd_agent and cmd_hub must each pass install_binary a directory" >&2
	exit 1
}
echo "install_binary: ok"
