#!/bin/sh
# install.sh installs or upgrades machinator on this host: `agent` for a
# host's agent, running as a systemd unit; `hub` for the hub, running as a
# Docker Compose stack. Re-running either mode with new arguments reconfigures
# and restarts in place — the script owns no state beyond what it writes to
# disk, so running it again is how you change anything.
#
# `agent` also takes --bin-dir and --config-dir to install an agent beside a
# hub on the same host, --units, --timers and --monitor-only for a host that is
# only watched, --user, --docker-proxy and --act-units to run that agent without
# root, --no-start to leave the agent as it is, stopped or running, and --token -
# to read the token from standard input instead of argv.
#
# POSIX sh on purpose: this runs on whatever /bin/sh a fresh VPS has, before
# anything else is installed.
set -eu

PROG=$(basename "$0")
REPO="blagojsk/machinator"
GITHUB_API="https://api.github.com/repos/${REPO}/releases/latest"
GITHUB_RELEASES="https://github.com/${REPO}/releases/download"

# pack is the buildpack builder an application of kind buildpack is built
# with — an external tool the agent does not ship, like git and the compose
# plugin. The version is pinned rather than resolved: a host must not silently
# gain a new build tool because upstream released one, and moving it is an
# edit to this file that a person reads.
PACK_REPO="buildpacks/pack"
PACK_VERSION="v0.40.9"
PACK_RELEASES="https://github.com/${PACK_REPO}/releases/download"

# ---------------------------------------------------------------- helpers --

die() {
	printf '%s: %s\n' "$PROG" "$1" >&2
	exit 1
}

have() { command -v "$1" >/dev/null 2>&1; }

usage() {
	cat <<EOF
Usage:
  $PROG agent --hub <url> [--token <token|-> | --env-file <path>] [--version <v>] [--interval 10s]
              [--docker /var/run/docker.sock|none] [--source <url-or-path>]
              [--github-token <token>] [--with-pack] [--relay]
              [--bin-dir /usr/local/bin] [--config-dir /etc/machinator]
              [--units <globs>] [--timers <name.timer=maxage,...>]
              [--certs <name[@host:port],...>] [--monitor-only] [--no-start]
              [--user <name> [--docker-proxy] [--act-units <name.service,...>]]
  $PROG hub [--version <v>] [--listen 127.0.0.1:8080] [--dir /opt/machinator]
            [--install-docker] [--source <url-or-path>] [--github-token <token>] [--with-backup]
  $PROG --help

Must be run as root. Installs the machinator binary to /usr/local/bin (with
a "mach" symlink) and, per mode, a systemd unit or a Docker Compose stack.
hub --with-backup also writes the hub backup and restore drill units, an environment file and a passphrase file
under /etc/machinator, and enables nothing; --dir then holds no comma, since it is listed in a comma-separated
setting.
--source overrides the release download location with a URL or a local
directory serving the same layout as GitHub Releases, for testing; --version
is required alongside it, since there is then no releases API to ask.
--github-token sends "Authorization: token <token>" to the releases API and
to the release asset downloads, for a private repository; get one with
"gh auth token" if the GitHub CLI is set up, or from \$GH_TOKEN. Unused
together with --source, since that path never talks to GitHub.
--with-pack installs the pinned pack release for this host's architecture to
/usr/local/bin, verified against the SHA-256 published beside it. Only an
application of kind buildpack needs it; a Dockerfile or a static site is
built by Docker, which the host already has.
--relay prepares this host to relay for hosts that have no public address:
it creates the machinator-relay user, whose only privilege is forwarding a
Unix socket, the directory those sockets are bound in, and the sshd block
that allows it. The hub writes that user's authorized_keys itself, through a
configure_relay command; nothing here installs a key.
--env-file reads MACHINATOR_AGENT_TOKEN and MACHINATOR_GITHUB_TOKEN from NAME=value lines of a file, without
sourcing it, so neither is on a command line; it cannot be combined with --token.
--token - reads the token from the first line of standard input, so it is
never on a command line. --bin-dir and --config-dir move the binary (and the
"mach" link) and agent.env, and the unit's paths with them; the defaults keep
every existing install where it is. --units (comma-separated globs) and
--timers (comma-separated name.timer=maxage) and --certs (comma-separated
name[@host:port]) are written to agent.env as MACHINATOR_AGENT_UNITS,
MACHINATOR_AGENT_TIMERS and MACHINATOR_AGENT_CERTS. --monitor-only makes the
agent refuse every command but the log kinds and drops the bin dir from the
unit's writable paths. A path or list holding whitespace, a quote, a
backslash or \$ is refused, since systemd reads agent.env literally.
The agent token is optional: without one in --token or in --env-file, the one <config-dir>/agent.env already
holds is kept. With no such token the install exits 2, unless --no-start is given, which writes it empty.
--no-start writes the binary, agent.env and the unit and reloads systemd, and does not enable, start or restart
machinator-agent. A Docker proxy that is on is still restarted.
--user runs the agent as its own system user instead of root, created when it does not exist, in its own group
only; it needs --monitor-only and one of --docker none and --docker-proxy. agent.env is then 0640 root:<name>.
--docker-proxy lets that agent read containers through "machinator docker-proxy", a read-only proxy of Docker's
socket: it writes the proxy's user, socket and service units, and enables and starts neither. A proxy that is
already on is restarted at every install, with --no-start too.
--act-units (exact unit names ending in .service) writes the polkit rule that lets the --user user start, stop
and restart those units, and the agent the same list; it needs polkit 0.106 or later.
EOF
}

# usage_die is die for a mistake in how the script was invoked: it prints the
# usage alongside the message and exits 2, distinct from a failure while
# running (exit 1) — the same split machinator's own CLI makes.
usage_die() {
	printf '%s: %s\n' "$PROG" "$1" >&2
	usage >&2
	exit 2
}

require_root() {
	[ "$(id -u)" -eq 0 ] || die "must be run as root"
}

require_linux() {
	[ "$(uname -s)" = "Linux" ] || die "only Linux hosts are supported"
}

# detect_arch maps uname -m to the arch suffix the release tarballs use.
detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) echo amd64 ;;
	aarch64 | arm64) echo arm64 ;;
	*) die "unsupported architecture: $(uname -m)" ;;
	esac
}

# fetch URL DEST [GH_TOKEN] downloads with curl or wget, whichever is
# installed. GH_TOKEN, when given, is sent as "Authorization: token
# GH_TOKEN" — every api.github.com endpoint honors it, private repository
# included. It does nothing for a plain github.com/OWNER/REPO/releases/...
# browser download URL: that path answers 404 to a bearer token no matter
# how valid it is, which is why a release asset is fetched through
# fetch_asset below instead, once a token is in play.
# Named gh_token, not token: this is a bare (non-"local") sh assignment, and
# cmd_agent's own $token — the host token, unrelated to GitHub — lives in the
# same global namespace one call up the stack.
fetch() {
	url=$1
	dest=$2
	gh_token=${3:-}
	if have curl; then
		if [ -n "$gh_token" ]; then
			check_gh_token "$gh_token"
			curl -fsSL -K - -o "$dest" "$url" <<EOF
header = "Authorization: token $gh_token"
EOF
		else
			curl -fsSL -o "$dest" "$url"
		fi
	elif have wget; then
		if [ -n "$gh_token" ]; then
			wget_with_token "$dest" "$url" "$gh_token" ""
		else
			wget -q -O "$dest" "$url"
		fi
	else
		die "neither curl nor wget is installed"
	fi
}

# check_gh_token TOKEN refuses a token that cannot sit inside a quoted value of a curl or wget config.
check_gh_token() {
	case $1 in
	*[\"\'\\[:space:]]*) die "the GitHub token holds a quote, a backslash or whitespace" ;;
	esac
}

# wget_with_token DEST URL TOKEN ACCEPT downloads with wget, the token in a 0600 --config file that this function
# removes after wget returns, whatever it returned: a token on wget's command line is readable in /proc. No trap:
# fetch runs inside $(...) subshells. A wget without --config (busybox) cannot be given a header any other way.
wget_with_token() {
	dest=$1
	url=$2
	gh_token=$3
	accept=$4
	check_gh_token "$gh_token"
	wget --help 2>&1 | grep -q -- '--config' ||
		die "this wget cannot read a config file, so it cannot carry the GitHub token off its command line; install curl"
	cfg=$(umask 077 && mktemp) || die "could not create a temporary file"
	{
		printf 'header = Authorization: token %s\n' "$gh_token"
		if [ -n "$accept" ]; then
			printf 'header = Accept: %s\n' "$accept"
		fi
	} >"$cfg"
	status=0
	wget -q --config="$cfg" -O "$dest" "$url" || status=$?
	rm -f "$cfg"
	return "$status"
}

# gen_hex32 prints 32 random hex characters (16 bytes) for a generated secret.
gen_hex32() {
	if have openssl; then
		openssl rand -hex 16
	else
		od -An -tx1 -N16 /dev/urandom | tr -d ' \n'
	fi
}

# gen_secrets_key prints MACHINATOR_SECRETS_KEY: base64 of 32 random bytes.
# base64 without openssl is base64(1), which is on every distribution the
# installer supports; -w0 is a GNU extension the BSD tool refuses, so the
# newlines are stripped after the fact instead.
gen_secrets_key() {
	if have openssl; then
		openssl rand -base64 32
	else
		head -c 32 /dev/urandom | base64 | tr -d '\n'
	fi
}

# resolve_version prints VERSION as given, or the latest release's tag_name
# read out of the GitHub API with sed — no jq, so a fresh VPS needs nothing
# beyond curl or wget. GH_TOKEN authenticates the API call against a private
# repository.
resolve_version() {
	ver=$1
	source=$2
	gh_token=$3
	if [ -n "$ver" ]; then
		echo "$ver"
		return 0
	fi
	if [ -n "$source" ]; then
		usage_die "--version is required together with --source"
	fi
	tmp=$(mktemp)
	fetch "$GITHUB_API" "$tmp" "$gh_token"
	tag=$(sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' "$tmp" | head -n1)
	rm -f "$tmp"
	[ -n "$tag" ] || die "could not read tag_name from $GITHUB_API"
	echo "$tag"
}

# sha256_check FILE CHECKSUMS verifies FILE's digest against its entry in a
# goreleaser-style checksums.txt ("<sha256>  <filename>" per line).
sha256_check() {
	file=$1
	checksums=$2
	name=$(basename "$file")
	want=$(awk -v n="$name" '$2 == n { print $1; exit }' "$checksums")
	[ -n "$want" ] || die "$name is not listed in $(basename "$checksums")"
	if have sha256sum; then
		got=$(sha256sum "$file" | awk '{ print $1 }')
	elif have shasum; then
		got=$(shasum -a 256 "$file" | awk '{ print $1 }')
	else
		die "neither sha256sum nor shasum is installed"
	fi
	[ "$got" = "$want" ] || die "checksum mismatch for $name: got $got, want $want"
}

# github_asset_id TAG NAME GH_TOKEN prints the numeric id of the release
# asset called NAME on TAG's release, read out of the release JSON with
# sed/awk — no jq. An asset's own "id" line always precedes its "name"
# line; the "id" nested one level inside it, the uploader's, always follows
# its name — so pairing each "name" line with the most recent "id" line seen
# never picks up the wrong one.
github_asset_id() {
	tag=$1
	name=$2
	gh_token=$3
	tmp=$(mktemp)
	fetch "https://api.github.com/repos/${REPO}/releases/tags/${tag}" "$tmp" "$gh_token"
	id=$(awk -v want="$name" '
		/"id": *[0-9]+,/ {
			line = $0
			sub(/.*"id": */, "", line)
			sub(/,.*/, "", line)
			last_id = line
		}
		/"name": *"/ {
			line = $0
			sub(/.*"name": *"/, "", line)
			sub(/".*/, "", line)
			if (line == want) { print last_id; exit }
		}
	' "$tmp")
	rm -f "$tmp"
	[ -n "$id" ] || die "release asset $name not found on tag $tag"
	echo "$id"
}

# fetch_asset ID DEST GH_TOKEN downloads a release asset by its numeric id
# through the REST API — the one path that honors a token against a private
# repository. The plain browser download URL fetch() otherwise uses answers
# 404 to a bearer token no matter how valid it is, so this is only reached
# once a token is in play.
fetch_asset() {
	id=$1
	dest=$2
	gh_token=$3
	url="https://api.github.com/repos/${REPO}/releases/assets/${id}"
	if have curl; then
		check_gh_token "$gh_token"
		curl -fsSL -K - -H "Accept: application/octet-stream" -o "$dest" "$url" <<EOF
header = "Authorization: token $gh_token"
EOF
	elif have wget; then
		wget_with_token "$dest" "$url" "$gh_token" "application/octet-stream"
	else
		die "neither curl nor wget is installed"
	fi
}

# download_release VERSION ARCH SOURCE DESTDIR GH_TOKEN populates DESTDIR
# with the release tarball and checksums.txt, verifies the tarball, and
# prints its filename. SOURCE, when given, is a URL or a local directory
# serving the same two files instead of GitHub Releases — the test suite's
# local file server — and never needs GH_TOKEN, which authenticates only the
# GitHub Releases path.
download_release() {
	ver=$1
	arch=$2
	source=$3
	destdir=$4
	gh_token=$5

	if [ -n "$source" ]; then
		tarball="machinator_${ver}_linux_${arch}.tar.gz"
		case "$source" in
		http://* | https://*)
			fetch "${source%/}/${tarball}" "$destdir/$tarball"
			fetch "${source%/}/checksums.txt" "$destdir/checksums.txt"
			;;
		*)
			[ -d "$source" ] || usage_die "--source $source is neither a URL nor a directory"
			cp "$source/$tarball" "$destdir/$tarball"
			cp "$source/checksums.txt" "$destdir/checksums.txt"
			;;
		esac
	else
		# A GitHub Releases asset name never carries the tag's leading "v" —
		# goreleaser's .Version strips it, and only the tag and the URL path
		# below keep it. --source's fixture, above, is free to name its files
		# however its caller likes, install_test.sh's "v"-prefixed version
		# included, so this stripping is only correct on this branch. The
		# checksums asset is not called "checksums.txt" either; it is saved
		# locally under that name regardless, so sha256_check below never
		# needs to know the real one.
		release_ver=${ver#v}
		tarball="machinator_${release_ver}_linux_${arch}.tar.gz"
		checksums_name="machinator_${release_ver}_checksums.txt"
		if [ -n "$gh_token" ]; then
			tarball_id=$(github_asset_id "$ver" "$tarball" "$gh_token")
			checksums_id=$(github_asset_id "$ver" "$checksums_name" "$gh_token")
			fetch_asset "$tarball_id" "$destdir/$tarball" "$gh_token"
			fetch_asset "$checksums_id" "$destdir/checksums.txt" "$gh_token"
		else
			fetch "${GITHUB_RELEASES}/${ver}/${tarball}" "$destdir/$tarball"
			fetch "${GITHUB_RELEASES}/${ver}/${checksums_name}" "$destdir/checksums.txt"
		fi
	fi

	sha256_check "$destdir/$tarball" "$destdir/checksums.txt"
	echo "$tarball"
}

# refuse_unsafe FLAG VALUE refuses a value systemd would not read back as
# written from an env file, or that would break the unit's substitution.
refuse_unsafe() {
	case "$2" in
	*[[:space:]]* | *\'* | *\"* | *\\* | *\$*) usage_die "$1 must not hold whitespace, a quote, a backslash or \$" ;;
	esac
}

# require_abs_dir FLAG VALUE: an absolute path with nothing the unit
# substitution treats specially.
require_abs_dir() {
	refuse_unsafe "$1" "$2"
	case "$2" in
	/*) ;;
	*) usage_die "$1 must be an absolute path" ;;
	esac
	case "$2" in
	*[\|\&]*) usage_die "$1 must not hold | or &" ;;
	esac
}

# install_binary VERSION ARCH SOURCE GH_TOKEN BIN_DIR downloads, verifies and
# installs the machinator binary to BIN_DIR, with the mach alias
# alongside it — re-running this, with the same or a different version, is
# how a host upgrades.
install_binary() {
	ver=$1
	arch=$2
	source=$3
	gh_token=$4
	target=$5
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT

	tarball=$(download_release "$ver" "$arch" "$source" "$tmp" "$gh_token")
	tar -C "$tmp" -xzf "$tmp/$tarball"
	[ -f "$tmp/machinator" ] || die "machinator binary not found inside $tarball"
	mkdir -p "$target"
	install -m 0755 "$tmp/machinator" "$target/machinator"
	ln -sf machinator "$target/mach"

	rm -rf "$tmp"
	trap - EXIT
}

# install_pack downloads the pinned pack release for ARCH and installs it to
# /usr/local/bin, verified against the SHA-256 the release publishes beside
# the tarball. That sidecar is "<sha256>  <filename>", which is exactly the
# shape sha256_check already reads, so the check here is the same one the
# machinator tarball goes through.
install_pack() {
	arch=$1
	case "$arch" in
	amd64) pack_tarball="pack-${PACK_VERSION}-linux.tgz" ;;
	arm64) pack_tarball="pack-${PACK_VERSION}-linux-arm64.tgz" ;;
	*) die "no pack release for $arch" ;;
	esac
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT

	fetch "${PACK_RELEASES}/${PACK_VERSION}/${pack_tarball}" "$tmp/$pack_tarball"
	fetch "${PACK_RELEASES}/${PACK_VERSION}/${pack_tarball}.sha256" "$tmp/checksums.txt"
	sha256_check "$tmp/$pack_tarball" "$tmp/checksums.txt"

	tar -C "$tmp" -xzf "$tmp/$pack_tarball"
	[ -f "$tmp/pack" ] || die "pack binary not found inside $pack_tarball"
	install -m 0755 "$tmp/pack" /usr/local/bin/pack

	rm -rf "$tmp"
	trap - EXIT
}

# http_status URL prints the HTTP status code URL answered with, or 000 if
# the connection itself failed — never a token or a host secret to send, so
# this is a plain reachability probe, not an authenticated one.
http_status() {
	url=$1
	code=""
	if have curl; then
		code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 3 "$url" 2>/dev/null) || true
	else
		code=$(wget -t 1 -T 3 -q -S -O /dev/null "$url" 2>&1 | awk '/^ *HTTP\// { c = $2 } END { print c }')
	fi
	[ -n "$code" ] && echo "$code" || echo 000
}

# wait_for_hub LISTEN polls http://LISTEN/version for up to 60 seconds. It is
# unauthenticated (GET /version takes no bearer at all) so this needs no
# token, and "up" is a 200. The fallback stays for --version pinned to a
# release older than v0.1.0's own history has any, but --source can point at
# a local build that predates it: any other non-000 code still means the hub
# answered at all and just does not recognize the path.
wait_for_hub() {
	listen=$1
	case "$listen" in
	0.0.0.0:*) host_port="127.0.0.1:${listen#*:}" ;;
	*) host_port=$listen ;;
	esac
	url="http://${host_port}/version"

	deadline=$(($(date +%s) + 60))
	while [ "$(date +%s)" -lt "$deadline" ]; do
		code=$(http_status "$url")
		case "$code" in
		200) return 0 ;;
		000) ;;
		*)
			echo "note: $url answered $code, not 200 - this release predates the /version endpoint; treating the hub as up because it answered at all"
			return 0
			;;
		esac
		sleep 1
	done
	die "hub did not answer $url within 60s"
}

# ------------------------------------------------------------------- agent --

# read_env_file PATH sets token and github_token from the NAME=value lines of PATH, which is read and never sourced.
# Only MACHINATOR_AGENT_TOKEN and MACHINATOR_GITHUB_TOKEN are accepted; the value of a line is never printed.
read_env_file() {
	path=$1
	[ -f "$path" ] || die "--env-file $path is not a file"
	n=0
	while IFS= read -r line || [ -n "$line" ]; do
		n=$((n + 1))
		line=${line%"$(printf '\r')"}
		case $line in
		'' | '#'*) ;;
		MACHINATOR_AGENT_TOKEN=*) token=${line#*=} ;;
		MACHINATOR_GITHUB_TOKEN=*) github_token=${line#*=} ;;
		*) die "--env-file line $n is not MACHINATOR_AGENT_TOKEN=... or MACHINATOR_GITHUB_TOKEN=..." ;;
		esac
	done <"$path"
}

# resolve_agent_token CONFIG_DIR TOKEN NO_START sets token: TOKEN when given, else the one CONFIG_DIR/agent.env
# holds, else empty when NO_START is set. The value is never printed.
resolve_agent_token() {
	token=$2
	[ -z "$token" ] || return 0
	if [ -f "$1/agent.env" ]; then
		# systemd takes the last assignment of a name.
		token=$(sed -n 's/^MACHINATOR_AGENT_TOKEN=//p' "$1/agent.env" | sed -n '$p' | tr -d '\r')
	fi
	[ -n "$token" ] || [ -n "$3" ] ||
		usage_die "no agent token: give --token or MACHINATOR_AGENT_TOKEN in --env-file; $1/agent.env holds none"
}

# valid_user_name NAME: the name reaches a sed program, a polkit rule, file paths and unit files.
valid_user_name() (
	LC_ALL=C
	case $1 in
	'' | [!a-z_]* | *[!a-z0-9_-]*) exit 1 ;;
	esac
	[ "${#1}" -le 32 ]
)

# valid_unit_list LIST: comma-separated exact unit names, each one model.ValidName accepts, ending in .service.
valid_unit_list() (
	LC_ALL=C
	case $1 in
	'' | ,* | *, | *,,*) exit 1 ;;
	esac
	IFS=,
	set -f
	for u in $1; do
		case $u in
		[!A-Za-z0-9]* | *[!A-Za-z0-9._@:-]*) exit 1 ;;
		*.service) ;;
		*) exit 1 ;;
		esac
		[ "${#u}" -le 256 ] || exit 1
	done
)

# polkit_at_least_106: polkit answers "0.105" up to the release it renumbered, and a bare "121" or later after it.
polkit_at_least_106() {
	have pkaction || return 1
	polkit_version=$(pkaction --version 2>/dev/null | awk '{ print $NF; exit }')
	polkit_major=${polkit_version%%.*}
	polkit_minor=0
	case $polkit_version in
	*.*)
		polkit_minor=${polkit_version#*.}
		polkit_minor=${polkit_minor%%.*}
		;;
	esac
	case $polkit_major in '' | *[!0-9]*) return 1 ;; esac
	case $polkit_minor in '' | *[!0-9]*) return 1 ;; esac
	[ "$polkit_major" -gt 0 ] || [ "$polkit_minor" -ge 106 ]
}

# check_service_user NAME refuses, before anything is written, a user the installer could not create or must not
# run a service as.
check_service_user() {
	if id "$1" >/dev/null 2>&1; then
		[ "$(id -u "$1")" -ne 0 ] || die "user $1 has uid 0; give a user that is not root"
		getent group "$1" >/dev/null 2>&1 || die "user $1 exists without a group $1"
		# The unit's User= brings every group of the account along, and docker, sudo, disk or lxd is as good as root.
		user_groups=$(id -nG "$1")
		[ "$user_groups" = "$1" ] || die "user $1 must be in its own group only, and is in: $user_groups"
	else
		have useradd || die "useradd is needed to create the user $1"
		! getent group "$1" >/dev/null 2>&1 || die "a group $1 exists without a user $1"
	fi
}

# preflight_watched USER DOCKER_PROXY ACT_UNITS ROOT holds every refusal of a --user install that depends on the
# host; ROOT is empty outside the tests.
preflight_watched() {
	check_service_user "$1"
	# systemd gives an existing StateDirectory, and all that is in it, to the unit's user.
	state_dir=$4/var/lib/$1
	if [ -e "$state_dir" ] || [ -L "$state_dir" ]; then
		[ "$(ls -ld "$state_dir" | awk '{ print $3 }')" = "$1" ] ||
			die "/var/lib/$1 exists and is not $1's; give another user or remove it"
	fi
	if [ -n "$2" ]; then
		getent group docker >/dev/null 2>&1 || die "--docker-proxy needs Docker: no group docker"
		[ -S "$4/var/run/docker.sock" ] || die "--docker-proxy needs Docker: no socket /var/run/docker.sock"
		check_service_user machinator-docker-proxy
	fi
	if [ -n "$3" ]; then
		polkit_at_least_106 && [ -d "$4/etc/polkit-1/rules.d" ] || die "--act-units needs polkit 0.106 or later"
	fi
}

# create_service_user NAME creates a system user with its own group, no home and no login shell, in no other group.
create_service_user() {
	if id "$1" >/dev/null 2>&1; then
		return 0
	fi
	user_shell=/usr/sbin/nologin
	[ -x "$user_shell" ] || user_shell=/sbin/nologin
	useradd --system --user-group --no-create-home --home-dir /nonexistent --shell "$user_shell" "$1"
	echo "created user $1"
}

# write_agent_env CONFIG_DIR USER writes CONFIG_DIR/agent.env from cmd_agent's settings: 0600 root:root, or with
# USER 0640 root:USER.
write_agent_env() {
	env_file_out=$1/agent.env
	env_docker=$docker_sock
	[ -z "$docker_proxy" ] || env_docker=/run/machinator-docker-proxy.sock
	(
		umask 077
		{
			printf 'MACHINATOR_HUB_URL=%s\n' "$hub_url"
			printf 'MACHINATOR_AGENT_TOKEN=%s\n' "$token"
			printf 'MACHINATOR_AGENT_INTERVAL=%s\n' "$interval"
			printf 'MACHINATOR_AGENT_DOCKER=%s\n' "$env_docker"
			[ -z "$docker_proxy" ] || printf 'MACHINATOR_AGENT_DOCKER_READ_ONLY=true\n'
			[ -z "$units" ] || printf 'MACHINATOR_AGENT_UNITS=%s\n' "$units"
			[ -z "$timers" ] || printf 'MACHINATOR_AGENT_TIMERS=%s\n' "$timers"
			[ -z "$certs" ] || printf 'MACHINATOR_AGENT_CERTS=%s\n' "$certs"
			[ -z "$monitor_only" ] || printf 'MACHINATOR_AGENT_MONITOR_ONLY=true\n'
			[ -z "$act_units" ] || printf 'MACHINATOR_AGENT_ACT_UNITS=%s\n' "$act_units"
			[ -z "$2" ] || printf 'MACHINATOR_AGENT_STATE_DIR=/var/lib/%s\n' "$2"
		} >"$env_file_out"
	)
	if [ -n "$2" ]; then
		chown "root:$2" "$env_file_out"
		chmod 0640 "$env_file_out"
	else
		chown root:root "$env_file_out"
		chmod 0600 "$env_file_out"
	fi
}

# write_polkit_rule NAME LIST RULES_DIR lets NAME start, stop and restart the units of LIST, which passed
# valid_unit_list, and answers nothing else.
write_polkit_rule() {
	rule_file=$3/49-$1.rules
	rule_units=$(printf '%s' "$2" | sed 's/,/", "/g')
	{
		printf '// Written by machinator install.sh: %s may start, stop and restart these units.\n' "$1"
		printf 'polkit.addRule(function(action, subject) {\n'
		printf '\tif (action.id == "org.freedesktop.systemd1.manage-units" && subject.user == "%s" &&\n' "$1"
		printf '\t\t["%s"].indexOf(action.lookup("unit")) >= 0 &&\n' "$rule_units"
		printf '\t\t["start", "stop", "restart"].indexOf(action.lookup("verb")) >= 0) {\n'
		printf '\t\treturn polkit.Result.YES;\n'
		printf '\t}\n'
		printf '});\n'
	} >"$rule_file"
	chown root:root "$rule_file"
	chmod 0644 "$rule_file"
}

# write_proxy_units BIN_DIR NAME UNIT_DIR writes the read-only Docker proxy's socket, which only root and NAME's
# group can open, and its service. Neither is enabled or started here.
write_proxy_units() {
	cat >"$3/machinator-docker-proxy.socket" <<PROXY_SOCKET_EOF
# machinator-docker-proxy.socket
[Unit]
Description=machinator read-only Docker proxy (socket)

[Socket]
ListenStream=/run/machinator-docker-proxy.sock
SocketUser=root
SocketGroup=$2
SocketMode=0660
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
PROXY_SOCKET_EOF
	cat >"$3/machinator-docker-proxy.service" <<PROXY_SERVICE_EOF
# machinator-docker-proxy.service
[Unit]
Description=machinator read-only Docker proxy
Requires=machinator-docker-proxy.socket
After=machinator-docker-proxy.socket docker.service
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
ExecStart=$1/machinator docker-proxy
User=machinator-docker-proxy
Group=machinator-docker-proxy
SupplementaryGroups=docker
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateNetwork=yes
RestrictAddressFamilies=AF_UNIX
CapabilityBoundingSet=
ReadWritePaths=-/run/docker.sock
Restart=on-failure
RestartSec=5
PROXY_SERVICE_EOF
	chown root:root "$3/machinator-docker-proxy.socket" "$3/machinator-docker-proxy.service"
	chmod 0644 "$3/machinator-docker-proxy.socket" "$3/machinator-docker-proxy.service"
}

# settle_proxy says how the proxy stands, once systemd has read its units. One that is already on is restarted every
# time: its socket would otherwise stay the group's it was opened for, and its process the version before.
settle_proxy() {
	if systemctl is-active --quiet machinator-docker-proxy.socket; then
		systemctl restart machinator-docker-proxy.socket
		echo "the Docker proxy was on and was restarted"
	else
		echo "the Docker proxy was not enabled or started; switch it on with:"
		echo "  systemctl enable --now machinator-docker-proxy.socket"
	fi
}

# remove_proxy_units UNIT_DIR stops, disables and removes the proxy's units; the socket goes first, so that
# nothing starts the service again. Its user is left.
remove_proxy_units() {
	for proxy_unit in machinator-docker-proxy.socket machinator-docker-proxy.service; do
		if [ -f "$1/$proxy_unit" ]; then
			systemctl disable --now "$proxy_unit"
			rm -f "$1/$proxy_unit"
		fi
	done
}

# remove_polkit_rules KEEP RULES_DIR removes every rule this script wrote but the user KEEP's, so that no user of an
# earlier install keeps a right this one did not give.
remove_polkit_rules() {
	for old_rule in "$2"/49-*.rules; do
		[ "$old_rule" != "$2/49-$1.rules" ] || continue
		if [ -f "$old_rule" ] && grep -q '^// Written by machinator install\.sh: ' "$old_rule"; then
			rm -f "$old_rule"
		fi
	done
}

# write_watched_files BIN_DIR NAME DOCKER_PROXY ACT_UNITS UNIT_DIR RULES_DIR writes what a --user install was
# asked for and removes what an earlier one left that was not asked for this time. An install without --user, NAME
# empty, only removes.
write_watched_files() {
	if [ -n "$3" ]; then
		write_proxy_units "$1" "$2" "$5"
	else
		remove_proxy_units "$5"
	fi
	if [ -n "$4" ]; then
		write_polkit_rule "$2" "$4" "$6"
		remove_polkit_rules "$2" "$6"
	else
		remove_polkit_rules "" "$6"
	fi
}

# start_agent NO_START restarts an active agent and enables and starts an inactive one; with NO_START, neither.
start_agent() {
	[ -z "$1" ] || return 0
	# is-active on a unit that was never enabled exits non-zero, which set -e
	# would otherwise treat as this script's own failure.
	if systemctl is-active --quiet machinator-agent; then
		systemctl restart machinator-agent
	else
		systemctl enable --now machinator-agent
	fi
}

# warn_deploy_tools MONITOR_ONLY names the tools of a deploy, which the agent does not ship, that this host lacks.
# None is fatal, since monitoring works without them, but a deploy would fail with nothing to say why. An agent that
# only monitors refuses a deploy anyway.
warn_deploy_tools() {
	[ -z "$1" ] || return 0
	have git || echo "warning: git not found; deploys will fail until it is installed"
	docker compose version >/dev/null 2>&1 ||
		echo "warning: docker compose not found; deploys will fail until the compose plugin is installed"
}

cmd_agent() {
	hub_url=""
	token=""
	version=""
	interval="10s"
	docker_sock="/var/run/docker.sock"
	source=""
	github_token=""
	env_file=""
	with_pack=""
	relay=""
	bin_dir="/usr/local/bin"
	config_dir="/etc/machinator"
	units=""
	timers=""
	certs=""
	monitor_only=""
	no_start=""
	run_user=""
	docker_proxy=""
	docker_given=""
	act_units=""

	while [ $# -gt 0 ]; do
		case "$1" in
		--hub)
			[ $# -ge 2 ] || usage_die "--hub requires a value"
			hub_url=$2
			shift 2
			;;
		--token)
			[ $# -ge 2 ] || usage_die "--token requires a value"
			token=$2
			shift 2
			;;
		--version)
			[ $# -ge 2 ] || usage_die "--version requires a value"
			version=$2
			shift 2
			;;
		--interval)
			[ $# -ge 2 ] || usage_die "--interval requires a value"
			interval=$2
			shift 2
			;;
		--docker)
			[ $# -ge 2 ] || usage_die "--docker requires a value"
			docker_sock=$2
			docker_given=1
			shift 2
			;;
		--source)
			[ $# -ge 2 ] || usage_die "--source requires a value"
			source=$2
			shift 2
			;;
		--github-token)
			[ $# -ge 2 ] || usage_die "--github-token requires a value"
			github_token=$2
			shift 2
			;;
		--env-file)
			[ $# -ge 2 ] || usage_die "--env-file requires a value"
			env_file=$2
			shift 2
			;;
		--with-pack)
			with_pack=1
			shift
			;;
		--relay)
			relay=yes
			shift
			;;
		--bin-dir)
			[ $# -ge 2 ] || usage_die "--bin-dir requires a value"
			bin_dir=$2
			shift 2
			;;
		--config-dir)
			[ $# -ge 2 ] || usage_die "--config-dir requires a value"
			config_dir=$2
			shift 2
			;;
		--units)
			[ $# -ge 2 ] || usage_die "--units requires a value"
			units=$2
			shift 2
			;;
		--timers)
			[ $# -ge 2 ] || usage_die "--timers requires a value"
			timers=$2
			shift 2
			;;
		--certs)
			[ $# -ge 2 ] || usage_die "--certs requires a value"
			certs=$2
			shift 2
			;;
		--monitor-only)
			monitor_only=1
			shift
			;;
		--no-start)
			no_start=1
			shift
			;;
		--user)
			[ $# -ge 2 ] && [ -n "$2" ] || usage_die "--user requires a value"
			run_user=$2
			shift 2
			;;
		--docker-proxy)
			docker_proxy=1
			shift
			;;
		--act-units)
			[ $# -ge 2 ] || usage_die "--act-units requires a value"
			act_units=$2
			shift 2
			;;
		--help | -h)
			usage
			exit 0
			;;
		*) usage_die "unknown flag: $1" ;;
		esac
	done

	[ -n "$hub_url" ] || usage_die "--hub is required"
	if [ -n "$env_file" ]; then
		[ -z "$token" ] || usage_die "--env-file and --token cannot be used together"
		read_env_file "$env_file"
	fi
	if [ "$token" = "-" ]; then
		IFS= read -r token || true
		token=${token%"$(printf '\r')"}
		[ -n "$token" ] || usage_die "--token - read an empty token from standard input"
	fi
	require_abs_dir --bin-dir "$bin_dir"
	require_abs_dir --config-dir "$config_dir"
	refuse_unsafe --units "$units"
	refuse_unsafe --timers "$timers"
	refuse_unsafe --certs "$certs"
	refuse_unsafe --act-units "$act_units"
	if [ -n "$run_user" ]; then
		valid_user_name "$run_user" ||
			usage_die "--user must be a user name of a-z, 0-9, _ and -, at most 32 characters"
		case $run_user in
		root | docker | machinator-docker-proxy) usage_die "--user must not be $run_user" ;;
		esac
		if [ -n "$docker_given" ] && [ "$docker_sock" != "none" ]; then
			usage_die "--user takes --docker none or --docker-proxy"
		fi
		missing=""
		[ -n "$monitor_only" ] || missing="--monitor-only"
		[ -n "$docker_given$docker_proxy" ] || missing="${missing:+$missing and }--docker none or --docker-proxy"
		[ -z "$missing" ] || usage_die "--user needs $missing"
		[ -z "$docker_proxy" ] || [ -z "$docker_given" ] || usage_die "--docker-proxy cannot be given with --docker"
	else
		[ -z "$docker_proxy" ] || usage_die "--docker-proxy needs --user"
		[ -z "$act_units" ] || usage_die "--act-units needs --user"
	fi
	[ -z "$act_units" ] || valid_unit_list "$act_units" ||
		usage_die "--act-units takes comma-separated unit names ending in .service, with no glob"
	[ "$docker_sock" = "none" ] && docker_sock=""

	require_root
	require_linux
	have systemctl || die "agent mode requires systemd (systemctl not found)"
	[ -z "$run_user" ] || preflight_watched "$run_user" "$docker_proxy" "$act_units" ""
	resolve_agent_token "$config_dir" "$token" "$no_start"
	warn_deploy_tools "$monitor_only"

	arch=$(detect_arch)
	version=$(resolve_version "$version" "$source" "$github_token")
	echo "installing machinator $version ($arch)..."
	install_binary "$version" "$arch" "$source" "$github_token" "$bin_dir"

	if [ -n "$with_pack" ]; then
		echo "installing pack $PACK_VERSION ($arch)..."
		install_pack "$arch"
	fi

	if [ -n "$run_user" ]; then
		create_service_user "$run_user"
		[ -z "$docker_proxy" ] || create_service_user machinator-docker-proxy
	fi

	mkdir -p "$config_dir"
	chmod 0755 "$config_dir"
	write_agent_env "$config_dir" "$run_user"

	write_agent_unit "$bin_dir" "$config_dir" "$monitor_only" "$run_user" "$docker_proxy" /etc/systemd/system
	write_watched_files "$bin_dir" "$run_user" "$docker_proxy" "$act_units" \
		/etc/systemd/system /etc/polkit-1/rules.d
	systemctl daemon-reload
	[ -z "$docker_proxy" ] || settle_proxy
	start_agent "$no_start"

	if [ -n "$relay" ]; then
		install_relay
	fi

	echo
	if [ -n "$no_start" ]; then
		echo "machinator-agent is installed and was not started"
		return 0
	fi
	echo "machinator-agent is running; last 5 journal lines:"
	journalctl -u machinator-agent -n 5 --no-pager || true
	echo
	echo "reporting to $hub_url"
}

# install_relay prepares this host to relay for hosts with no public address:
# the machinator-relay user a reverse tunnel connects as, the directory its
# forwarded sockets are bound in, and the sshd block that lets it forward one
# socket and do nothing else.
#
# No key is installed here. The hub writes that user's authorized_keys through
# a configure_relay command, whole file at a time, so the set of hosts allowed
# to relay through this one is the hub's to say and never drifts from what it
# thinks it is.
install_relay() {
	relay_user=machinator-relay
	relay_home=/home/$relay_user
	# Kept byte-for-byte in step with model.RelaySocketDir, which is what the
	# hub names in a configure_tunnel and what the proxy container mounts.
	relay_sockets=/var/lib/machinator/relay

	if id "$relay_user" >/dev/null 2>&1; then
		echo "user $relay_user already exists"
	elif have useradd; then
		# A real home and a nologin shell: sshd needs the home for
		# authorized_keys, and `ssh -N` requests no session at all, so a shell
		# that refuses one costs the tunnel nothing and closes the account.
		useradd --create-home --home-dir "$relay_home" --shell /usr/sbin/nologin "$relay_user" 2>/dev/null ||
			useradd --create-home --home-dir "$relay_home" --shell /sbin/nologin "$relay_user"
		echo "created user $relay_user"
	else
		die "--relay needs useradd to create the $relay_user user"
	fi

	mkdir -p "$relay_home/.ssh"
	touch "$relay_home/.ssh/authorized_keys"
	chown -R "$relay_user:$relay_user" "$relay_home/.ssh"
	chmod 0700 "$relay_home/.ssh"
	chmod 0600 "$relay_home/.ssh/authorized_keys"

	# Where sshd binds the socket each host behind NAT forwards from, owned by
	# the user that binds it. The proxy container mounts this directory, which
	# is how the Caddy on this host reaches a socket at all — a port on the
	# loopback address would be the host's loopback and not the container's.
	mkdir -p "$relay_sockets"
	chown "$relay_user:$relay_user" "$relay_sockets"
	chmod 0755 "$relay_sockets"

	# A drop-in where sshd reads one, and the main file otherwise. Appended to
	# rather than rewritten either way, and only once: a Match block runs to
	# the end of the file, so a second copy would be dead text under the first.
	if [ -d /etc/ssh/sshd_config.d ]; then
		relay_conf=/etc/ssh/sshd_config.d/machinator-relay.conf
	else
		relay_conf=/etc/ssh/sshd_config
	fi
	if grep -q "^Match User $relay_user" "$relay_conf" 2>/dev/null; then
		echo "sshd already has a $relay_user block in $relay_conf"
	else
		cat >>"$relay_conf" <<RELAY_SSHD_EOF

# Written by machinator: the account hosts with no public address forward
# their proxy through. What they forward to is a Unix socket under
# $relay_sockets and never a port — but sshd gates a socket forward on
# AllowTcpForwarding too, so "remote" is as narrow as this can be: only a
# forward the client asks this host to listen for, never one out of it. With
# GatewayPorts at its default no, even that would land on the loopback address.
# StreamLocalBindUnlink lets a reconnecting host rebind the socket it left
# behind.
Match User $relay_user
    AllowTcpForwarding remote
    AllowStreamLocalForwarding remote
    StreamLocalBindUnlink yes
    GatewayPorts no
    AllowAgentForwarding no
    X11Forwarding no
    PermitTTY no
    PermitTunnel no
RELAY_SSHD_EOF
		echo "added a $relay_user block to $relay_conf"
	fi

	# One of the two names the unit goes by, whichever this distribution uses.
	# A reload that fails is reported and not fatal: the block is on disk
	# either way, and a person can apply it.
	systemctl reload ssh 2>/dev/null || systemctl reload sshd 2>/dev/null ||
		echo "warning: could not reload sshd; reload it to let $relay_user forward"

	echo "this host can now relay; attach one with: mach host tunnel attach HOST --relay $(hostname)"
}

# write_agent_unit BIN_DIR CONFIG_DIR MONITOR_ONLY USER DOCKER_PROXY UNIT_DIR installs the systemd unit.
# This heredoc is kept byte-for-byte identical to
# deploy/machinator-agent.service — `make install-check` diffs the two —
# because the unit shipped in the repository is the one people read to
# understand what the agent is allowed to touch. Only the lines naming the
# default paths are rewritten, after the paths passed require_abs_dir, and with
# USER the lines that make the agent root and give it Docker's socket.
write_agent_unit() {
	unit_bin=$1
	unit_config=$2
	unit_monitor=$3
	unit_user=$4
	unit_proxy=$5
	unit_dir=$6
	if [ -n "$unit_monitor" ]; then
		unit_rw='\1'
	else
		unit_rw="\\1 $unit_bin"
	fi
	unit_sed="s|^ExecStart=/usr/local/bin/machinator agent\$|ExecStart=$unit_bin/machinator agent|;
s|^EnvironmentFile=/etc/machinator/agent.env\$|EnvironmentFile=$unit_config/agent.env|;
s|^# Put \(.*\) in /etc/machinator/agent.env,|# Put \1 in $unit_config/agent.env,|;
s|^ReadWritePaths=\(.*\) /usr/local/bin\$|ReadWritePaths=$unit_rw|"
	if [ -n "$unit_user" ]; then
		unit_after=d
		unit_paths=/run/dbus/system_bus_socket
		if [ -n "$unit_proxy" ]; then
			unit_after="s|.*|After=machinator-docker-proxy.socket|"
			unit_paths="$unit_paths -/run/machinator-docker-proxy.sock"
		fi
		unit_sed="s|, mode 0600\\.\$|, mode 0640.|;
s|^# Runs as root to read systemd and the Docker socket\\.\$|User=$unit_user\\
Group=$unit_user\\
SupplementaryGroups=systemd-journal|;
/^After=docker\\.service\$/$unit_after
s|^ReadWritePaths=/var/run/docker\\.sock .*\$|ReadWritePaths=$unit_paths|;
s|^# /var/lib/machinator, |# /var/lib/$unit_user, |;
s|^StateDirectory=machinator\$|StateDirectory=$unit_user|;
$unit_sed"
	fi
	sed "$unit_sed" >"$unit_dir/machinator-agent.service" <<'AGENT_UNIT_EOF'
# Put MACHINATOR_HUB_URL and MACHINATOR_AGENT_TOKEN in /etc/machinator/agent.env, mode 0600.
# The token comes from `machinator host add <name>` run on the hub.

[Unit]
Description=machinator agent
After=network-online.target
Wants=network-online.target
After=docker.service

[Service]
Type=simple
# Runs as root to read systemd and the Docker socket.
EnvironmentFile=/etc/machinator/agent.env
ExecStart=/usr/local/bin/machinator agent
Restart=always
RestartSec=5

NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
# /run/dbus/system_bus_socket is how `systemctl` reaches systemd itself.
# Verified on an Ubuntu host under this exact hardening: unit
# collection, container collection and a restart all worked with ProtectSystem
# strict and only these two paths writable.
# A bin dir at the end of this line is where a self_update command writes its
# replacement binary beside the running one, then renames it in; a
# monitor-only install leaves it off.
ReadWritePaths=/var/run/docker.sock /run/dbus/system_bus_socket /usr/local/bin
# /var/lib/machinator, created and made writable by systemd, is where a
# deploy keeps each application's checkout and its .env: ProtectSystem=strict
# would otherwise make the whole of /var read-only to this unit.
StateDirectory=machinator

[Install]
WantedBy=multi-user.target
AGENT_UNIT_EOF
}

# --------------------------------------------------------------------- hub --

# write_hub_env DIR VERSION LISTEN writes the hub's DIR/.env, mode 0600.
# A release is tagged v1.2.3 and its images 1.2.3.
write_hub_env() {
	env_dir=$1

	# A re-run keeps the existing database password: PostgreSQL only honors
	# POSTGRES_PASSWORD the first time it initializes its data volume, so a new
	# one would name a password the database does not have. The hub's own role's,
	# POSTGRES_HUB_PASSWORD, is kept the same way, and added to an .env written
	# before that role.
	pg_password=""
	hub_password=""
	if [ -f "$env_dir/.env" ]; then
		pg_password=$(sed -n 's/^POSTGRES_PASSWORD=//p' "$env_dir/.env" | head -n1)
		hub_password=$(sed -n 's/^POSTGRES_HUB_PASSWORD=//p' "$env_dir/.env" | head -n1)
	fi
	[ -n "$pg_password" ] || pg_password=$(gen_hex32)
	[ -n "$hub_password" ] || hub_password=$(gen_hex32)

	# The same reasoning, for a worse failure: every variable and secret the hub
	# holds is encrypted under a key derived from this one, so a re-run that
	# minted a new key would leave every stored value unreadable. Generated once
	# and kept for the life of the install.
	secrets_key=""
	if [ -f "$env_dir/.env" ]; then
		secrets_key=$(sed -n 's/^MACHINATOR_SECRETS_KEY=//p' "$env_dir/.env" | head -n1)
	fi
	[ -n "$secrets_key" ] || secrets_key=$(gen_secrets_key)

	# Whatever else the operator put there -- a webhook, an allow list, another POSTGRES_USER -- is theirs to keep.
	kept=""
	if [ -f "$env_dir/.env" ]; then
		kept=$(grep -vE '^(POSTGRES_(HUB_)?PASSWORD|MACHINATOR_(SECRETS_KEY|VERSION|HUB_BIND))=' "$env_dir/.env" || true)
	fi

	(
		umask 077
		cat >"$env_dir/.env" <<EOF
POSTGRES_PASSWORD=$pg_password
POSTGRES_HUB_PASSWORD=$hub_password
MACHINATOR_SECRETS_KEY=$secrets_key
MACHINATOR_VERSION=${2#v}
MACHINATOR_HUB_BIND=$3
EOF
		[ -z "$kept" ] || printf '%s\n' "$kept" >>"$env_dir/.env"
	)
	chmod 0600 "$env_dir/.env"
}

# move_postgres DIR moves the hub's data into the PostgreSQL that DIR/compose.yml names, when an older one wrote the
# volume: its image refuses to start on that. DIR/compose.yml.before and DIR/.env.before are what the install ran on;
# they come back, and that stack with them, if anything fails. The older data stays in the volume beside the new.
# cmd_hub holds the install's lock, so helper containers found here are an interrupted run's.
move_postgres() (
	dir=$1
	from=""
	stopped=0
	created=0
	swapped=""
	finished=0

	compose() { docker compose -f "$dir/compose.yml" --env-file "$dir/.env" "$@"; }
	in_volume() { docker run --rm --network none -v "$vol:/vol" --entrypoint sh "$image" -euc "$1"; }
	drop_helpers() {
		docker stop -t 60 "$from" "$to" >/dev/null 2>&1 || true
		docker rm -v "$from" "$to" >/dev/null 2>&1 || true
	}
	helpers_gone() { left=$(docker ps -q --filter "name=$vol-move-") && [ -z "$left" ]; }
	major_of() { docker run --rm --network none --entrypoint sh "$1" -c 'echo "$PG_MAJOR"'; }
	a_number() { case "$1" in '' | *[!0-9]*) return 1 ;; esac; }
	put_files_back() {
		[ -f "$dir/compose.yml.before" ] || return 0
		mv "$dir/compose.yml.before" "$dir/compose.yml"
		if [ -f "$dir/.env.before" ]; then mv "$dir/.env.before" "$dir/.env"; else rm -f "$dir/.env"; fi
	}
	finish() {
		trap - EXIT
		trap '' HUP INT TERM
		[ -z "$from" ] || drop_helpers
		[ "$finished" -eq 0 ] || exit 0
		if [ "$stopped" -eq 0 ]; then
			put_files_back
			die "could not tell whether the database has to move; the hub was left as it was"
		fi
		# A copy left in place would pass for the database at the next run.
		if ! helpers_gone || { [ "$created" -eq 1 ] && ! in_volume "rm -rf /vol/$new.new${swapped:+ /vol/$new}"; }; then
			die "the database was not moved and the hub is down, its data unchanged; run this again once Docker answers"
		fi
		put_files_back
		# Its output may be a terminal that is gone.
		compose up -d >/dev/null 2>&1 ||
			die "the database was not moved and the hub did not start again, its data unchanged: docker compose up -d"
		die "the database was not moved to PostgreSQL $new; the install is as it was, its data unchanged"
	}
	trap finish EXIT
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM

	db_image() { sed -n '/^  db:$/,/^  [^ ]/s/^    image: //p'; }
	db_setting() { sed -n "/^  db:\$/,/^  [^ ]/s/^      $1: //p" | sed 's/^"\(.*\)"$/\1/'; }
	config=$(compose config)
	image=$(printf '%s\n' "$config" | db_image)
	user=$(printf '%s\n' "$config" | db_setting POSTGRES_USER)
	vol=$(printf '%s\n' "$config" | sed -n '/^volumes:$/,/^[^ v]/s/^    name: //p')
	[ -n "$image" ] && [ -n "$user" ] && [ -n "$vol" ] || exit 1
	volumes=$(docker volume ls --format '{{.Name}}')
	if ! printf '%s\n' "$volumes" | grep -qxF -e "$vol"; then
		finished=1
		exit 0
	fi

	new=$(major_of "$image")
	a_number "$new"
	versions=$(in_volume 'cd /vol; for f in [0-9][0-9]/docker/PG_VERSION; do [ ! -s "$f" ] || cat "$f"; done')
	old=$(printf '%s\n' "$versions" | sort -n | tail -n 1)
	[ -z "$old" ] || a_number "$old"
	if [ -z "$old" ] || [ "$old" -ge "$new" ]; then
		finished=1
		exit 0
	fi
	# The image that wrote the data: another build of it can own the files as another user or sort text differently.
	# A compose.yml copied by hand already names the new one, and may not be readable with the .env beside it.
	config=$(docker compose -f "$dir/compose.yml.before" --env-file "$dir/.env.before" config 2>/dev/null || true)
	old_image=$(printf '%s\n' "$config" | db_image)
	[ "$(major_of "$old_image" 2>/dev/null || true)" = "$old" ] || old_image=postgres:$old-alpine
	[ "$(major_of "$old_image")" = "$old" ]

	echo "moving the database from PostgreSQL $old to $new; the hub is down until it is done..."
	from=$vol-move-from
	to=$vol-move-to
	stopped=1
	compose stop
	drop_helpers
	# Two servers on one data directory would corrupt it, and each container hides its own from the other.
	users=$(docker ps -q --filter "volume=$vol")
	if [ -n "$users" ]; then
		echo "another container uses the volume $vol: docker ps --filter volume=$vol" >&2
		exit 1
	fi
	created=1
	# A start of the new image on the older data was refused, and left its own directory empty.
	in_volume "rm -rf /vol/$new.new
		[ ! -d /vol/$new/docker ] || rmdir /vol/$new/docker
		[ ! -e /vol/$new ] || rmdir /vol/$new
		install -d -o postgres -g postgres -m 0700 /vol/$new.new"
	docker run -d --name "$from" --network none -v "$vol:/var/lib/postgresql" "$old_image" >/dev/null
	# The password is this start's own: the dump sets the one the superuser had.
	docker run -d --name "$to" --network none -v "$vol:/vol" -e PGDATA="/vol/$new.new/docker" -e POSTGRES_DB=postgres \
		-e POSTGRES_USER="$user" -e POSTGRES_PASSWORD="$(gen_hex32)" "$image" >/dev/null
	for c in "$from" "$to"; do
		n=0
		# Over TCP: the server the image runs while it initialises a directory has none.
		until docker exec "$c" pg_isready -q -h 127.0.0.1 -U "$user"; do
			n=$((n + 1))
			[ "$n" -lt 120 ] || exit 1
			sleep 1
		done
	done

	query() { docker exec "$1" psql -XqAt -v ON_ERROR_STOP=1 -U "$user" -d "$2" -c "$3" </dev/null; }
	rows="SELECT string_agg(format('%s.%s=%s', schemaname, tablename, (xpath('/row/c/text()', query_to_xml(
		format('SELECT count(*) AS c FROM %I.%I', schemaname, tablename), false, true, '')))[1]), ' '
		ORDER BY schemaname, tablename) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')"
	# The new server has its superuser already, and the dump would create it again.
	superuser=$(query "$from" postgres "SELECT format('CREATE ROLE %I;', current_user)")
	docker exec "$from" sh -euc 'umask 077; pg_dumpall -U "$1" -f "/var/lib/postgresql/$2.new/all.sql"' sh "$user" "$new"
	docker exec "$to" sh -euc 'umask 077; grep -vxF -e "$2" "/vol/$3.new/all.sql" >"/vol/$3.new/restore.sql"
		psql -Xq -v ON_ERROR_STOP=1 -U "$1" -d postgres -f "/vol/$3.new/restore.sql" >/dev/null' \
		sh "$user" "$superuser" "$new"
	databases=$(query "$from" postgres "SELECT datname FROM pg_database WHERE datallowconn ORDER BY datname")
	while IFS= read -r database; do
		before=$(query "$from" "$database" "$rows")
		after=$(query "$to" "$database" "$rows")
		[ "$before" = "$after" ] || exit 1
		query "$to" "$database" 'ANALYZE'
	done <<EOF
$databases
EOF

	docker stop -t 60 "$to" "$from" >/dev/null
	trap '' HUP INT TERM
	swapped=1
	in_volume "rm /vol/$new.new/all.sql /vol/$new.new/restore.sql
		mv /vol/$new.new /vol/$new
		sync"
	finished=1
	rm -f "$dir/compose.yml.before" "$dir/.env.before"
	# While signals are still ignored: a closed terminal can send more than one. cmd_hub's own start shows a failure.
	compose up -d >/dev/null 2>&1 || true
	cat <<EOF
the database is on PostgreSQL $new. The data of $old is still in the volume; once you no longer need it:
  docker run --rm -v $vol:/vol $image rm -rf /vol/$old
EOF
)

cmd_hub() {
	version=""
	listen="127.0.0.1:8080"
	dir="/opt/machinator"
	install_docker=0
	with_backup=0
	source=""
	github_token=""

	while [ $# -gt 0 ]; do
		case "$1" in
		--version)
			[ $# -ge 2 ] || usage_die "--version requires a value"
			version=$2
			shift 2
			;;
		--listen)
			[ $# -ge 2 ] || usage_die "--listen requires a value"
			listen=$2
			shift 2
			;;
		--dir)
			[ $# -ge 2 ] || usage_die "--dir requires a value"
			dir=$2
			shift 2
			;;
		--install-docker)
			install_docker=1
			shift
			;;
		--with-backup)
			with_backup=1
			shift
			;;
		--source)
			[ $# -ge 2 ] || usage_die "--source requires a value"
			source=$2
			shift 2
			;;
		--github-token)
			[ $# -ge 2 ] || usage_die "--github-token requires a value"
			github_token=$2
			shift 2
			;;
		--help | -h)
			usage
			exit 0
			;;
		*) usage_die "unknown flag: $1" ;;
		esac
	done

	if [ "$with_backup" -eq 1 ]; then
		require_abs_dir --dir "$dir"
		case "$dir" in
		*,*) usage_die "--dir must not hold a comma" ;;
		esac
	fi

	require_root
	require_linux
	arch=$(detect_arch)

	if ! have docker; then
		if [ "$install_docker" -eq 1 ]; then
			echo "docker not found; running: curl -fsSL https://get.docker.com | sh"
			curl -fsSL https://get.docker.com | sh
		else
			die "docker is required. Install it yourself with:
  curl -fsSL https://get.docker.com | sh
or re-run this command with --install-docker to have it run that for you."
		fi
	fi
	docker compose version >/dev/null 2>&1 ||
		die "the docker compose plugin is required (docker compose version failed)"

	version=$(resolve_version "$version" "$source" "$github_token")
	echo "installing machinator $version ($arch)..."
	install_binary "$version" "$arch" "$source" "$github_token" /usr/local/bin

	mkdir -p "$dir"
	chmod 0755 "$dir"
	have flock || die "flock is required (package util-linux)"
	exec 9>"$dir/.install.lock"
	flock -n 9 || die "another install is running in $dir"
	# compose.yml.before last: it says that both are there. An interrupted run's are what the install still ran on.
	if [ -f "$dir/compose.yml" ] && [ ! -f "$dir/compose.yml.before" ]; then
		rm -f "$dir/.env.before"
		[ ! -f "$dir/.env" ] || cp -p "$dir/.env" "$dir/.env.before"
		cp -p "$dir/compose.yml" "$dir/compose.yml.new"
		mv "$dir/compose.yml.new" "$dir/compose.yml.before"
	fi
	write_compose_file "$dir/compose.yml"

	write_hub_env "$dir" "$version" "$listen"

	# A signal is move_postgres's to answer: it rolls back and fails, or finishes and the hub still has to start.
	trap : HUP INT TERM
	move_postgres "$dir"
	rm -f "$dir/compose.yml.before" "$dir/.env.before"
	docker compose -f "$dir/compose.yml" --env-file "$dir/.env" up -d
	trap - HUP INT TERM

	[ "$with_backup" -eq 0 ] || install_hub_backup "$dir" /etc/systemd/system /etc/machinator

	echo "waiting for the hub to answer on $listen..."
	wait_for_hub "$listen"

	cat <<EOF

machinator hub $version is running at http://$listen. Two steps left:

  1. Put a TLS-terminating reverse proxy (Caddy or nginx) in front of $listen.
  2. Bootstrap the organization — the dashboard has no shared password, so
     this is how you get an account, a fleet to put hosts in, and a host:

       docker compose -f $dir/compose.yml exec hub machinator admin add --email <you> --name <you>
       docker compose -f $dir/compose.yml exec hub machinator org add <org>
       docker compose -f $dir/compose.yml exec hub machinator user add --org <org> --email <you> --name <you> --role owner
       docker compose -f $dir/compose.yml exec hub machinator host add <name> --org <org>

     "admin add" is the platform operator, for /admin; it belongs to no
     organization. "user add" is the account you actually sign in to the
     dashboard with.
EOF
}

# install_hub_backup DIR UNIT_DIR CONFIG_DIR writes the hub backup and restore drill units, the alert unit they name
# and, where they are not there already, the environment file and the key file. It enables nothing: a timer enabled
# before the bucket is filled in fails every night. Each unit is kept byte-for-byte identical to its file under
# deploy/ -- `make install-check` diffs them.
install_hub_backup() {
	dir=$1
	unit_dir=$2
	conf_dir=$3
	mkdir -p "$unit_dir" "$conf_dir"

	cat >"$unit_dir/machinator-hub-backup.service" <<'HUB_BACKUP_SERVICE_EOF'
[Unit]
Description=machinator hub database backup
Wants=network-online.target
After=network-online.target docker.service postgresql.service
OnFailure=machinator-alert@%N.service

[Service]
Type=oneshot
EnvironmentFile=/etc/machinator/hub-backup.env
ExecStart=/usr/local/bin/machinator hub backup
TimeoutStartSec=1h
HUB_BACKUP_SERVICE_EOF
	chmod 0644 "$unit_dir/machinator-hub-backup.service"

	cat >"$unit_dir/machinator-hub-backup.timer" <<'HUB_BACKUP_TIMER_EOF'
[Unit]
Description=machinator hub database backup at 03:30

[Timer]
OnCalendar=*-*-* 03:30:00
RandomizedDelaySec=5m
Persistent=true

[Install]
WantedBy=timers.target
HUB_BACKUP_TIMER_EOF
	chmod 0644 "$unit_dir/machinator-hub-backup.timer"

	cat >"$unit_dir/machinator-hub-restore-drill.service" <<'HUB_DRILL_SERVICE_EOF'
[Unit]
Description=machinator hub restore drill
Wants=network-online.target
After=network-online.target docker.service postgresql.service
OnFailure=machinator-alert@%N.service

[Service]
Type=oneshot
EnvironmentFile=/etc/machinator/hub-backup.env
ExecStart=/usr/local/bin/machinator hub restore-drill
TimeoutStartSec=1h
HUB_DRILL_SERVICE_EOF
	chmod 0644 "$unit_dir/machinator-hub-restore-drill.service"

	cat >"$unit_dir/machinator-hub-restore-drill.timer" <<'HUB_DRILL_TIMER_EOF'
[Unit]
Description=machinator hub restore drill on the first of each month at 05:00

[Timer]
OnCalendar=*-*-01 05:00:00
RandomizedDelaySec=5m
Persistent=true

[Install]
WantedBy=timers.target
HUB_DRILL_TIMER_EOF
	chmod 0644 "$unit_dir/machinator-hub-restore-drill.timer"

	cat >"$unit_dir/machinator-alert@.service" <<'HUB_ALERT_UNIT_EOF'
# Named in OnFailure= by the backup and drill units: `journalctl -t machinator-alert -p crit` lists what failed.
[Unit]
Description=machinator alert: %i failed

[Service]
Type=oneshot
SyslogIdentifier=machinator-alert
ExecStart=/usr/bin/echo "<2>%i failed; journalctl -u %i says why"
HUB_ALERT_UNIT_EOF
	chmod 0644 "$unit_dir/machinator-alert@.service"

	if [ ! -f "$conf_dir/hub-backup.env" ]; then
		(
			umask 077
			cat <<'HUB_BACKUP_ENV_EOF' |
# Environment for machinator-hub-backup.service and machinator-hub-restore-drill.service.
# Copy to /etc/machinator/hub-backup.env, mode 0600. systemd reads it literally: comments on their own lines only.

# Where PostgreSQL runs: compose (the db service of the hub's compose file) or local (this host's own).
MACHINATOR_HUB_BACKUP_SOURCE=
# compose only: the hub's compose file, an absolute path.
MACHINATOR_HUB_BACKUP_COMPOSE_FILE=/opt/machinator/compose.yml
# The hub's database.
MACHINATOR_HUB_BACKUP_DATABASE=machinator
# compose only: the role pg_dump connects as, one row-level security does not bind.
MACHINATOR_HUB_BACKUP_DATABASE_USER=machinator
# The object store's URL, http or https. Required.
MACHINATOR_HUB_BACKUP_S3_ENDPOINT=
# The region requests are signed for.
MACHINATOR_HUB_BACKUP_S3_REGION=us-east-1
# The bucket. Required.
MACHINATOR_HUB_BACKUP_S3_BUCKET=
# 1 addresses the bucket in the path, 0 or empty in the host name.
MACHINATOR_HUB_BACKUP_S3_PATH_STYLE=
# The access key id. Required.
MACHINATOR_HUB_BACKUP_S3_ACCESS_KEY_ID=
# The secret access key. Required; use a credential that can write and list but not delete, if the store allows.
MACHINATOR_HUB_BACKUP_S3_SECRET_ACCESS_KEY=
# The prefix every object is under: ends in a slash, never starts with one.
MACHINATOR_HUB_BACKUP_PREFIX=machinator-hub/
# The file holding the passphrase dumps are encrypted with. Copy it off this host: nothing opens a dump without it.
MACHINATOR_HUB_BACKUP_KEY_FILE=/etc/machinator/hub-backup.key
# Comma-separated absolute paths uploaded beside each dump; list the file that holds MACHINATOR_SECRETS_KEY.
MACHINATOR_HUB_BACKUP_FILES=
# Objects older than this are pruned, at least 24h.
MACHINATOR_HUB_BACKUP_KEEP=744h
# Where the encrypted dump is spooled, and removed from again.
MACHINATOR_HUB_BACKUP_DIR=/var/lib/machinator/hub-backup
# The restore drill fails when the newest dump is older than this.
MACHINATOR_HUB_BACKUP_MAX_AGE=48h
HUB_BACKUP_ENV_EOF
				sed -e "s|^MACHINATOR_HUB_BACKUP_SOURCE=.*|MACHINATOR_HUB_BACKUP_SOURCE=compose|" \
					-e "s|^MACHINATOR_HUB_BACKUP_COMPOSE_FILE=.*|MACHINATOR_HUB_BACKUP_COMPOSE_FILE=$dir/compose.yml|" \
					-e "s|^MACHINATOR_HUB_BACKUP_FILES=.*|MACHINATOR_HUB_BACKUP_FILES=$dir/.env|" \
					>"$conf_dir/hub-backup.env"
		)
		chmod 0600 "$conf_dir/hub-backup.env"
	fi
	if [ ! -f "$conf_dir/hub-backup.key" ]; then
		(
			umask 077
			gen_hex32 >"$conf_dir/hub-backup.key"
		)
		chmod 0600 "$conf_dir/hub-backup.key"
	fi
	systemctl daemon-reload

	cat <<EOF

Hub backup is installed but not enabled. Three steps left:

  1. Copy $conf_dir/hub-backup.key somewhere off this host. Every dump is
     encrypted with it, and nothing opens one without it.
  2. Fill in the object store settings in $conf_dir/hub-backup.env.
  3. Enable the timers:

       systemctl enable --now machinator-hub-backup.timer machinator-hub-restore-drill.timer
EOF
}

# write_compose_file installs the Compose file. Kept byte-for-byte identical
# to deploy/compose.yml — `make install-check` diffs the two — for the same
# reason as the agent unit: one file read by people, one file that runs.
write_compose_file() {
	dest=$1
	cat >"$dest" <<'HUB_COMPOSE_EOF'
# Self-hosted hub: the released image beside its own PostgreSQL, one volume,
# the hub's port bound to MACHINATOR_HUB_BIND (loopback by default) — a
# TLS-terminating reverse proxy still goes in front for anything reachable
# off the host. install.sh writes this file and its .env verbatim;
# installing by hand instead, copy compose.env.example to .env next to this
# file (or pass --env-file) before `docker compose up -d`.
#
# POSTGRES_USER is a superuser, which row-level security does not bind: the backup dumps as it, and the hub
# refuses to run as it. db-role gives the hub an ordinary role of its own, on a new volume and on an old one.

services:
  db:
    image: postgres:19-alpine
    environment:
      POSTGRES_DB: ${POSTGRES_DB:-machinator}
      POSTGRES_USER: ${POSTGRES_USER:-machinator}
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
    # From 18 on the image lays data out under a major-version subdirectory of
    # /var/lib/postgresql; a volume at .../data, the pre-18 convention, makes it
    # refuse to start.
    volumes:
      - machinator-db-data:/var/lib/postgresql
    # No published port: only the hub, over the compose network, reaches it.
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U ${POSTGRES_USER:-machinator} -d ${POSTGRES_DB:-machinator}"]
      interval: 5s
      timeout: 5s
      retries: 10
    restart: unless-stopped

  # Runs to completion on every `up`, and changes nothing that is already right.
  db-role:
    image: postgres:19-alpine
    user: postgres
    depends_on:
      db:
        condition: service_healthy
    # The db container's own loopback, which the image trusts: no superuser password here, so one that no longer
    # matches the volume (an .env put back from a backup) cannot keep the hub from starting.
    network_mode: service:db
    environment:
      PGHOST: 127.0.0.1
      PGUSER: ${POSTGRES_USER:-machinator}
      PGDATABASE: ${POSTGRES_DB:-machinator}
      HUB_ROLE: machinator_hub
      HUB_PASSWORD: ${POSTGRES_HUB_PASSWORD:?set POSTGRES_HUB_PASSWORD in .env (openssl rand -hex 16)}
    entrypoint: ["/bin/sh", "-euc"]
    command:
      - |
        # It also goes into the hub's connection URL, where any other character would change what the URL says.
        case "$$HUB_PASSWORD" in
        *[!A-Za-z0-9._~-]*)
          echo 'db-role: POSTGRES_HUB_PASSWORD may hold only letters, digits and . _ ~ - (openssl rand -hex 16)' >&2
          exit 1
          ;;
        esac
        # Over TCP, unlike the healthcheck: the server the image runs while it initialises a volume has none.
        for i in $$(seq 60); do pg_isready -q && break; sleep 1; done
        # Over the network, where a password is asked for: set it only when it does not work already.
        export LOGIN_OK=0
        if PGPASSWORD="$$HUB_PASSWORD" psql -X -w -h db -U "$$HUB_ROLE" -c 'SELECT 1' >/dev/null 2>&1; then
          LOGIN_OK=1
        fi
        psql -X -w -q -1 -v ON_ERROR_STOP=1 -v VERBOSITY=terse -f - <<'SQL'
        \getenv role HUB_ROLE
        \getenv password HUB_PASSWORD
        \getenv login_ok LOGIN_OK
        -- The server logs the text of a statement that fails, and one of these holds the password.
        SET log_min_error_statement = panic;
        SET log_statement = none;
        SET log_min_duration_statement = -1;
        SELECT format('CREATE ROLE %I', :'role')
          WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'role') \gexec
        SELECT format('ALTER ROLE %I LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION', rolname)
          FROM pg_roles WHERE rolname = :'role'
          AND (NOT rolcanlogin OR rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication) \gexec
        SELECT format('ALTER ROLE %I PASSWORD %L', :'role', :'password') WHERE :'login_ok' <> '1' \gexec
        SELECT format('ALTER DATABASE %I OWNER TO %I', datname, :'role') FROM pg_database
          WHERE datname = current_database()
          AND datdba <> (SELECT oid FROM pg_roles WHERE rolname = :'role') \gexec
        -- What the superuser owns in the hub's schema: an older install's tables, or a restored dump's. REASSIGN
        -- OWNED refuses the bootstrap superuser, so one object at a time. A column's sequence follows its table.
        SELECT oid AS superuser FROM pg_roles WHERE rolname = current_user \gset
        SELECT format('ALTER %s %s OWNER TO %I',
            CASE relkind WHEN 'S' THEN 'SEQUENCE' WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW'
              WHEN 'f' THEN 'FOREIGN TABLE' WHEN 'c' THEN 'TYPE' ELSE 'TABLE' END,
            oid::regclass, :'role')
          FROM pg_class c
          WHERE relnamespace = 'public'::regnamespace AND relowner = :superuser
          AND relkind IN ('r', 'p', 'v', 'm', 'f', 'c', 'S')
          AND NOT EXISTS (SELECT FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid
            AND (d.deptype = 'e' OR (c.relkind = 'S' AND d.deptype IN ('a', 'i')))) \gexec
        SELECT format('ALTER ROUTINE %s OWNER TO %I', oid::regprocedure, :'role') FROM pg_proc p
          WHERE pronamespace = 'public'::regnamespace AND proowner = :superuser
          AND NOT EXISTS (SELECT FROM pg_depend d
            WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e') \gexec
        SELECT format('ALTER TYPE %s OWNER TO %I', oid::regtype, :'role') FROM pg_type t
          WHERE typnamespace = 'public'::regnamespace AND typowner = :superuser AND typtype IN ('d', 'e', 'r')
          AND NOT EXISTS (SELECT FROM pg_depend d
            WHERE d.classid = 'pg_type'::regclass AND d.objid = t.oid AND d.deptype = 'e') \gexec
        SQL

  hub:
    image: ghcr.io/blagojsk/machinator:${MACHINATOR_VERSION:-latest}
    # build: .   # local image instead of the released one; pair with MACHINATOR_VERSION=local
    depends_on:
      db:
        condition: service_healthy
      db-role:
        condition: service_completed_successfully
    environment:
      MACHINATOR_DATABASE_URL: "postgres://machinator_hub:${POSTGRES_HUB_PASSWORD}@db:5432/\
        ${POSTGRES_DB:-machinator}?sslmode=disable"
      # 0.0.0.0, not the binary's own loopback default: inside the container
      # the published port below has to reach a socket bound on every interface.
      MACHINATOR_HUB_LISTEN: 0.0.0.0:8080
      MACHINATOR_HUB_WEBHOOK: ${MACHINATOR_HUB_WEBHOOK:-}
      MACHINATOR_HUB_RETENTION: ${MACHINATOR_HUB_RETENTION:-168h}
      MACHINATOR_HUB_OFFLINE_AFTER: ${MACHINATOR_HUB_OFFLINE_AFTER:-60s}
      MACHINATOR_HUB_DISK_THRESHOLD: ${MACHINATOR_HUB_DISK_THRESHOLD:-90}
      MACHINATOR_GITHUB_TOKEN: ${MACHINATOR_GITHUB_TOKEN:-}
      MACHINATOR_RELEASES_REPO: ${MACHINATOR_RELEASES_REPO:-}
      MACHINATOR_SECRETS_KEY: ${MACHINATOR_SECRETS_KEY:-}
      MACHINATOR_HUB_API_ALLOW: ${MACHINATOR_HUB_API_ALLOW:-}
      MACHINATOR_HUB_DASHBOARD_ALLOW: ${MACHINATOR_HUB_DASHBOARD_ALLOW:-}
      MACHINATOR_HUB_TRUSTED_PROXIES: ${MACHINATOR_HUB_TRUSTED_PROXIES:-}
      MACHINATOR_HUB_APP_LABELS: ${MACHINATOR_HUB_APP_LABELS:-}
      MACHINATOR_HUB_APP_UNITS: ${MACHINATOR_HUB_APP_UNITS:-}
      MACHINATOR_HUB_HOSTED: ${MACHINATOR_HUB_HOSTED:-}
      MACHINATOR_HUB_PAYMENTS_PROVIDER: ${MACHINATOR_HUB_PAYMENTS_PROVIDER:-}
      MACHINATOR_HUB_AGENTAOS_KEY: ${MACHINATOR_HUB_AGENTAOS_KEY:-}
      MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET: ${MACHINATOR_HUB_AGENTAOS_WEBHOOK_SECRET:-}
      MACHINATOR_HUB_AGENTAOS_URL: ${MACHINATOR_HUB_AGENTAOS_URL:-}
      MACHINATOR_HUB_PUBLIC_URL: ${MACHINATOR_HUB_PUBLIC_URL:-}
      MACHINATOR_HUB_OIDC_ISSUER: ${MACHINATOR_HUB_OIDC_ISSUER:-}
      MACHINATOR_HUB_OIDC_CLIENT_ID: ${MACHINATOR_HUB_OIDC_CLIENT_ID:-}
      MACHINATOR_HUB_OIDC_CLIENT_SECRET: ${MACHINATOR_HUB_OIDC_CLIENT_SECRET:-}
      MACHINATOR_HUB_OIDC_SUBJECTS: ${MACHINATOR_HUB_OIDC_SUBJECTS:-}
      MACHINATOR_HUB_INSTALLER_URL: ${MACHINATOR_HUB_INSTALLER_URL:-}
      MACHINATOR_LOG_LEVEL: ${MACHINATOR_LOG_LEVEL:-info}
    ports:
      - "${MACHINATOR_HUB_BIND:-127.0.0.1:8080}:8080"
    restart: unless-stopped

volumes:
  machinator-db-data:
HUB_COMPOSE_EOF
}

# ------------------------------------------------------------------- main --

[ $# -ge 1 ] || usage_die "no command given"

case "$1" in
--help | -h | help)
	usage
	exit 0
	;;
agent)
	shift
	cmd_agent "$@"
	;;
hub)
	shift
	cmd_hub "$@"
	;;
*)
	usage_die "unknown command: $1"
	;;
esac
