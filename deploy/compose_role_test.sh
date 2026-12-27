#!/bin/sh
# Brings deploy/compose.yml up with a hub image built from this tree, on an empty volume and on one the compose file
# of before db-role initialised, on PostgreSQL 18, and proves the hub runs as an ordinary role, a second `up` changes
# nothing, a dump restored by the superuser is handed back to that role, and install.sh's move_postgres carries the
# older volume over or, when it fails or is interrupted, leaves the install as it was.
# Needs Docker with the compose plugin, Go and curl.
# MACHINATOR_COMPOSE_UNDER_TEST names another compose file, to see this fail on one without the step.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(dirname "$here")
compose=${MACHINATOR_COMPOSE_UNDER_TEST:-$here/compose.yml}
# Named from this tree's path, so two trees never share a project, a volume or an image.
slot=$(printf '%s' "$root" | cksum | awk '{print $1 % 900}')
project=machinator-composetest-$slot
image=ghcr.io/blagojsk/machinator:composetest-$slot
old_image=machinator-composetest-postgres:$slot
work=$(mktemp -d)
env_file=$work/env

dc() { file=$1; shift; docker compose -p "$project" -f "$file" --env-file "$env_file" "$@"; }
new() { dc "$compose" "$@"; }
old() { dc "$here/testdata/compose-superuser-hub.yml" "$@"; }

cleanup() {
	new down -v --remove-orphans >/dev/null 2>&1 || old down -v --remove-orphans >/dev/null 2>&1 || true
	docker rm -fv "$project-other" >/dev/null 2>&1 || true
	docker rmi "$image" "$old_image" >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

fail() {
	echo "compose_role_test: $1" >&2
	new ps -a >&2 || true
	new logs --tail 20 db-role hub >&2 || true
	exit 1
}

# env_file_with SUPERUSER_PASSWORD HUB_PASSWORD writes the stack's .env; the port is whatever is free.
env_file_with() {
	printf 'POSTGRES_PASSWORD=%s\nPOSTGRES_HUB_PASSWORD=%s\nMACHINATOR_VERSION=composetest-%s\nMACHINATOR_HUB_BIND=%s\n' \
		"$1" "$2" "$slot" 127.0.0.1: >"$env_file"
}

sql() { new exec -T db psql -X -qAt -v ON_ERROR_STOP=1 -U machinator -d machinator -c "$1"; }

answers() {
	for _ in $(seq 60); do
		addr=$(new port hub 8080 2>/dev/null) && curl -fsS -o /dev/null "http://$addr/login" 2>/dev/null && return 0
		sleep 1
	done
	fail "the hub does not answer"
}

# ordinary_role proves it from the hub's own sessions: what it connected as, and what that role owns.
ordinary_role() {
	got=$(sql "SELECT DISTINCT r.rolname, r.rolsuper, r.rolbypassrls FROM pg_stat_activity a
		JOIN pg_roles r ON r.rolname = a.usename
		WHERE a.datname = current_database() AND a.client_addr <> '127.0.0.1'")
	[ "$got" = 'machinator_hub|f|f' ] || fail "the hub's sessions are '$got', want machinator_hub, not super, no bypass"
	got=$(sql "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()")
	[ "$got" = machinator_hub ] || fail "the database belongs to $got"
	got=$(sql "SELECT count(*) FROM (
		SELECT relowner AS owner FROM pg_class WHERE relnamespace = 'public'::regnamespace
		UNION ALL SELECT proowner FROM pg_proc WHERE pronamespace = 'public'::regnamespace) o
		WHERE pg_get_userbyid(owner) <> 'machinator_hub'")
	[ "$got" = 0 ] || fail "$got objects of the hub's schema belong to another role"
	new exec -T hub machinator org add "org-$1" >/dev/null || fail "the hub's role cannot add an organization"
}

# state is what a second `up` must leave alone. db-role itself runs again, which is how it repairs.
state() {
	for s in db hub; do
		docker inspect -f '{{.Id}} {{.State.StartedAt}}' "$(new ps -q "$s")"
	done
	sql "SELECT xmin, rolpassword, rolsuper, rolbypassrls, rolcanlogin FROM pg_authid WHERE rolname = 'machinator_hub'"
	sql "SELECT xmin, datdba FROM pg_database WHERE datname = current_database()"
	sql "SELECT oid, xmin, relowner FROM pg_class WHERE relnamespace = 'public'::regnamespace ORDER BY oid"
}

second_up_changes_nothing() {
	before=$(state)
	new up -d >/dev/null 2>&1 || fail "the second up failed"
	answers
	[ "$(state)" = "$before" ] || fail "a second up changed something"
}

arch=$(go env GOARCH)
mkdir "$work/context" "$work/context/dist"
(cd "$root" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/context/dist/machinator-linux-$arch" .)
docker build -q --build-arg TARGETARCH="$arch" -t "$image" -f "$root/Dockerfile" "$work/context" >/dev/null

echo "compose_role_test: an empty volume"
env_file_with superpw hubpw
new up -d >/dev/null 2>&1 || fail "up failed on an empty volume"
answers
ordinary_role empty
second_up_changes_nothing

# A changed hub password is applied; a superuser password that no longer matches the volume does not matter.
env_file_with another-superpw another-hubpw
new up -d >/dev/null 2>&1 || fail "up failed after both passwords changed in .env"
answers
ordinary_role rotated

echo "compose_role_test: a password a URL would misread"
env_file_with superpw 'bad@hubpw/x'
! new up -d >/dev/null 2>&1 || fail "up accepted a password that changes the hub's URL"
new logs db-role 2>/dev/null | grep -q 'POSTGRES_HUB_PASSWORD may hold only' ||
	fail "db-role does not say what is wrong"
env_file_with another-superpw another-hubpw
new up -d >/dev/null 2>&1 || fail "up failed after the password was put right"
answers
ordinary_role corrected

echo "compose_role_test: a dump restored by the superuser"
new stop hub >/dev/null 2>&1
new exec -T db pg_dump -Fc -U machinator machinator >"$work/dump"
new exec -T db dropdb -U machinator machinator
new exec -T db createdb -U machinator machinator
new exec -T db pg_restore -U machinator --no-owner --no-privileges -d machinator <"$work/dump"
new up -d >/dev/null 2>&1 || fail "up failed after a restore"
answers
ordinary_role restored
new down -v >/dev/null 2>&1

echo "compose_role_test: a volume the old compose file initialised"
env_file_with superpw hubpw
old up -d >/dev/null 2>&1 || fail "the old compose file did not come up"
# The old hub migrates, then refuses its superuser role: exactly what such an install holds.
for _ in $(seq 60); do
	old logs hub 2>/dev/null | grep -q 'refusing to start' && break
	sleep 1
done
old logs hub 2>/dev/null | grep -q 'refusing to start' || fail "the old hub did not refuse its role"
got=$(sql "SELECT DISTINCT tableowner FROM pg_tables WHERE schemaname = 'public'")
[ "$got" = machinator ] || fail "the old volume's tables belong to '$got', want the superuser"
tables=$(sql "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")
sql "INSERT INTO organizations VALUES ('01234567', 'kept', now())"

install=$work/install
mkdir "$install" "$work/bin"
sh=$(command -v dash || command -v sh)
# install.sh up to its main part, with what needs root, a release or a fixed port stubbed.
{
	sed '/^# -* main --$/,$d' "$here/install.sh"
	cat <<'STUBS'
require_root() { :; }
require_linux() { :; }
resolve_version() { echo "$1"; }
install_binary() { :; }
wait_for_hub() { :; }
flock() { [ "$MISBEHAVE" != locked ]; }
have() { [ "$MISBEHAVE $1" != 'no-flock flock' ] && command -v "$1" >/dev/null 2>&1; }
cmd_hub "$@"
STUBS
} >"$work/hub.sh"
# A docker that notes each call and misbehaves at one step, as $MISBEHAVE says. A hangup reaches the installer and the
# subshell that calls docker, as a closed terminal's does.
cat >"$work/bin/docker" <<STUB
#!/bin/sh
real=$(command -v docker)
printf '%s\\n' "\$*" >>"$work/docker.log"
hangup() { kill -HUP \$PPID \$(ps -o ppid= -p \$PPID); }
case "\$MISBEHAVE \$*" in
hangup-in-dump*pg_dumpall*) hangup ;;
hangup-in-swap*"mv /vol/"*) hangup ;;
hangup-in-swap*' up -d') [ -e "$work/again" ] || { : >"$work/again"; hangup; kill -HUP \$\$; } ;;
no-version*postgres:19-alpine*PG_MAJOR*) exit 0 ;;
fail-after-swap*"mv /vol/"*) "\$real" "\$@"; exit 1 ;;
esac
exec "\$real" "\$@"
STUB
chmod +x "$work/bin/docker"
in_volume() { docker run --rm -v "${project}_machinator-db-data:/vol" postgres:19-alpine sh -c "$1"; }
install_hub() {
	: >"$work/docker.log"
	MISBEHAVE=$1 PATH="$work/bin:$PATH" "$sh" "$work/hub.sh" --dir "$install" --version "composetest-$slot" \
		--listen 127.0.0.1: >"$work/install.out" 2>&1
}
docker tag postgres:18-alpine "$old_image"
sed "s|postgres:18-alpine|$old_image|" "$here/testdata/compose-superuser-hub.yml" >"$work/old.yml"
cp "$work/old.yml" "$install/compose.yml"
cp "$env_file" "$install/.env"
export COMPOSE_PROJECT_NAME="$project"
# A start of the new image on the old volume is refused, and leaves an empty directory the move has to cope with.
new up -d db >/dev/null 2>&1 || true
for _ in $(seq 30); do
	in_volume '[ -d /vol/19/docker ]' && break
	sleep 1
done
in_volume '[ -d /vol/19/docker ] && [ -z "$(ls -A /vol/19/docker)" ]' ||
	fail "the refused start left no empty directory"

refused() {
	echo "compose_role_test: an install that is refused: $1"
	! install_hub "$1" || fail "$1 was not refused"
	grep -q "$2" "$work/install.out" || fail "$1 reads: $(cat "$work/install.out")"
	cmp -s "$install/compose.yml" "$work/old.yml" || fail "an install refused for $1 changed the compose file"
	! grep -q ' stop' "$work/docker.log" || fail "an install refused for $1 stopped the hub"
}
refused locked 'another install is running'
refused no-flock 'flock is required'
refused no-version 'the hub was left as it was'

for how in volume-in-use hangup-in-dump foreign-directory fail-after-swap; do
	echo "compose_role_test: a move that stops: $how"
	[ "$how" != volume-in-use ] ||
		docker run -d --name "$project-other" -v "${project}_machinator-db-data:/vol" --entrypoint sleep \
			postgres:19-alpine 600 >/dev/null
	[ "$how" != foreign-directory ] || in_volume 'mkdir -p /vol/19 && echo kept >/vol/19/note'
	! install_hub "$how" || fail "$how was not reported"
	[ "$how" != foreign-directory ] || [ "$(in_volume 'cat /vol/19/note; rm -r /vol/19')" = kept ] ||
		fail "a directory the move did not make was deleted"
	docker rm -fv "$project-other" >/dev/null 2>&1 || true
	case "$how" in
	volume-in-use | foreign-directory) ;;
	*) grep -q "move-from .* $old_image\$" "$work/docker.log" || fail "another image read the old data" ;;
	esac
	grep -q 'the install is as it was, its data unchanged' "$work/install.out" ||
		fail "the failure reads: $(cat "$work/install.out")"
	cmp -s "$install/compose.yml" "$work/old.yml" || fail "the old compose file is not back"
	cmp -s "$install/.env" "$env_file" || fail "the old .env is not back"
	[ ! -e "$install/compose.yml.before" ] || fail "the kept compose file was left behind"
	[ "$how" = volume-in-use ] || [ "$(in_volume 'ls /vol')" = 18 ] ||
		fail "the failed move left something in the volume"
	[ -z "$(docker ps -aq --filter "name=${project}_machinator-db-data-move")" ] || fail "a helper was left behind"
	got=""
	for _ in $(seq 60); do
		got=$(sql "SELECT name FROM organizations WHERE id = '01234567'" 2>/dev/null) && break
		sleep 1
	done
	[ "$got" = kept ] || fail "the old database holds '$got' after the failed move"
done

echo "compose_role_test: the move to the new PostgreSQL"
sql "CREATE DATABASE other" && new exec -T db psql -XqU machinator -d other -c 'CREATE TABLE t AS SELECT 1 AS n'
# As someone leaves it who copied the new compose file by hand, and not yet the line it needs.
cp "$compose" "$install/compose.yml"
grep -v '^POSTGRES_HUB_PASSWORD=' "$env_file" >"$install/.env"
install_hub hangup-in-swap || fail "the move failed: $(cat "$work/install.out")"
grep -q 'move-from .* postgres:18-alpine$' "$work/docker.log" || fail "the old data was not read with an image of 18"
[ "$(in_volume 'ls /vol' | tr '\n' ' ')" = '18 19 ' ] || fail "the volume does not hold the old data beside the new"
[ -z "$(in_volume 'find /vol -name "*.sql"')" ] || fail "a dump was left in the volume"
[ ! -e "$install/compose.yml.before" ] || fail "the kept compose file was left behind"
[ -e "$work/again" ] || fail "nothing interrupted the hub's start"
cp "$install/.env" "$env_file"
answers
[ "$(sql "SELECT current_setting('server_version_num')::int / 10000")" = 19 ] || fail "the database is not on 19"
[ "$(sql "SELECT name FROM organizations WHERE id = '01234567'")" = kept ] ||
	fail "the organization was lost in the move"
[ "$(new exec -T db psql -XqAtU machinator -d other -c 'SELECT n FROM t')" = 1 ] || fail "the other database was lost"
got=$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' "$(new ps -q db)")
install_hub none || fail "a second install failed: $(cat "$work/install.out")"
! grep -q 'moving the database' "$work/install.out" || fail "a second install moved the database again"
[ "$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' "$(new ps -q db)")" = "$got" ] || fail "it restarted the database"
ordinary_role old
[ "$(sql "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")" = "$tables" ] || fail "tables were lost"
second_up_changes_nothing

new logs >"$work/logs" 2>/dev/null || fail "the logs could not be read"
[ -s "$work/logs" ] || fail "the logs are empty"
for name in POSTGRES_PASSWORD POSTGRES_HUB_PASSWORD; do
	value=$(sed -n "s/^$name=//p" "$env_file")
	[ -n "$value" ] || fail "$name is not in the .env"
	! grep -qF -e "$value" "$work/logs" || fail "$name is in a log"
done
echo "compose_role_test: ok"
