#!/bin/sh
# Brings deploy/compose.yml up with a hub image built from this tree, on an empty volume and on one the compose file
# of before db-role initialised, on PostgreSQL 18, and proves the hub runs as an ordinary role, a second `up` changes
# nothing, a dump restored by the superuser is handed back to that role, and install.sh's move_postgres carries the
# older volume over or, when a step of it fails, leaves the install as it was.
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
work=$(mktemp -d)
env_file=$work/env

dc() { file=$1; shift; docker compose -p "$project" -f "$file" --env-file "$env_file" "$@"; }
new() { dc "$compose" "$@"; }
old() { dc "$here/testdata/compose-superuser-hub.yml" "$@"; }

cleanup() {
	new down -v --remove-orphans >/dev/null 2>&1 || old down -v --remove-orphans >/dev/null 2>&1 || true
	docker rmi "$image" >/dev/null 2>&1 || true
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
{
	echo 'set -eu; PROG=install.sh'
	sed -n '/^have() {/p; /^die() {/,/^}/p; /^gen_hex32() {/,/^}/p; /^move_postgres() (/,/^)/p' "$here/install.sh"
	echo 'move_postgres "$1"'
} >"$work/move.sh"
cat >"$work/bin/docker" <<STUB
#!/bin/sh
case "\$*" in *pg_dumpall*) exit 1 ;; esac
exec $(command -v docker) "\$@"
STUB
chmod +x "$work/bin/docker"
in_volume() { docker run --rm -v "${project}_machinator-db-data:/vol" postgres:19-alpine sh -c "$1"; }
as_the_installer_leaves_it() {
	cp "$here/testdata/compose-superuser-hub.yml" "$install/compose.yml.before"
	cp "$env_file" "$install/.env.before"
	cp "$compose" "$install/compose.yml"
	cp "$env_file" "$install/.env"
}
export COMPOSE_PROJECT_NAME="$project"

echo "compose_role_test: a move that fails"
as_the_installer_leaves_it
! PATH="$work/bin:$PATH" sh "$work/move.sh" "$install" >"$work/move.out" 2>&1 || fail "a failed dump was not reported"
grep -q 'the hub is back on 18, its data unchanged' "$work/move.out" ||
	fail "the failure reads: $(cat "$work/move.out")"
cmp -s "$install/compose.yml" "$here/testdata/compose-superuser-hub.yml" || fail "the old compose file is not back"
[ ! -e "$install/compose.yml.before" ] || fail "the kept compose file was left behind"
[ "$(in_volume 'ls /vol')" = 18 ] || fail "the failed move left something in the volume"
for _ in $(seq 60); do
	got=$(sql "SELECT name FROM organizations WHERE id = '01234567'" 2>/dev/null) && break
	sleep 1
done
[ "$got" = kept ] || fail "the old database holds '$got' after the failed move"

echo "compose_role_test: the move to the new PostgreSQL"
# A start of the new image on the old volume is refused, and leaves an empty directory the move has to cope with.
new up -d db >/dev/null 2>&1 || true
as_the_installer_leaves_it
sh "$work/move.sh" "$install" >"$work/move.out" 2>&1 || fail "the move failed: $(cat "$work/move.out")"
[ "$(in_volume 'ls /vol' | tr '\n' ' ')" = '18 19 ' ] || fail "the volume does not hold the old data beside the new"
new up -d >/dev/null 2>&1 || fail "up failed on the moved volume"
answers
[ "$(sql "SELECT current_setting('server_version_num')::int / 10000")" = 19 ] || fail "the database is not on 19"
[ "$(sql "SELECT name FROM organizations WHERE id = '01234567'")" = kept ] ||
	fail "the organization was lost in the move"
got=$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' "$(new ps -q db)")
sh "$work/move.sh" "$install" >"$work/move.out" 2>&1 || fail "a second move failed: $(cat "$work/move.out")"
[ ! -s "$work/move.out" ] || fail "a second move did something: $(cat "$work/move.out")"
[ "$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' "$(new ps -q db)")" = "$got" ] || fail "it restarted the database"
ordinary_role old
[ "$(sql "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")" = "$tables" ] || fail "tables were lost"
second_up_changes_nothing

if new logs 2>/dev/null | grep -qE 'hubpw'; then
	fail "a password is in a log"
fi
echo "compose_role_test: ok"
