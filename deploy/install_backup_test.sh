#!/bin/sh
# Runs install_hub_backup from install.sh as install.sh hub --with-backup calls it, with systemctl stubbed and the
# target directories under a temporary root, and the --dir refusals through the real script.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() {
	echo "install_backup: $1" >&2
	exit 1
}

mkdir "$work/bin"
cat >"$work/bin/systemctl" <<STUB
#!/bin/sh
echo "\$*" >>"$work/systemctl.log"
STUB
chmod +x "$work/bin/systemctl"
PATH="$work/bin:$PATH"

{
	echo 'set -eu'
	sed -n '/^have() {/p' "$here/install.sh"
	sed -n '/^gen_hex32() {/,/^}/p' "$here/install.sh"
	sed -n '/^install_hub_backup() {/,/^}/p' "$here/install.sh"
	echo 'install_hub_backup "$@"'
} >"$work/run.sh"

mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }

units="$work/units"
conf="$work/conf"
out=$(sh "$work/run.sh" /srv/m "$units" "$conf")

for f in machinator-hub-backup.service machinator-hub-backup.timer machinator-hub-restore-drill.service \
	machinator-hub-restore-drill.timer machinator-alert@.service; do
	[ -f "$units/$f" ] || fail "$f was not written"
	[ "$(mode "$units/$f")" = 644 ] || fail "$f is not mode 644"
done
for f in hub-backup.env hub-backup.key; do
	[ -f "$conf/$f" ] || fail "$f was not written"
	[ "$(mode "$conf/$f")" = 600 ] || fail "$f is not mode 600"
done
[ "$(find "$units" "$conf" -type f | wc -l)" -eq 7 ] || fail "expected seven files"

printf '%s' "$out" | grep -q "$conf/hub-backup.key" || fail "the output does not name the key file"
key=$(head -n 1 "$conf/hub-backup.key")
[ -n "$key" ] || fail "the key file is empty"
case "$out" in *"$key"*) fail "the output holds the key's content" ;; esac
! grep -q enable "$work/systemctl.log" || fail "a timer was enabled"
grep -qx 'daemon-reload' "$work/systemctl.log" || fail "systemd was not reloaded"

grep -qx 'MACHINATOR_HUB_BACKUP_SOURCE=compose' "$conf/hub-backup.env" || fail "SOURCE is not compose"
grep -qx 'MACHINATOR_HUB_BACKUP_COMPOSE_FILE=/srv/m/compose.yml' "$conf/hub-backup.env" || fail "COMPOSE_FILE is wrong"
grep -qx 'MACHINATOR_HUB_BACKUP_FILES=/srv/m/.env' "$conf/hub-backup.env" || fail "FILES is wrong"
for name in SOURCE COMPOSE_FILE DATABASE DATABASE_USER S3_ENDPOINT S3_REGION S3_BUCKET S3_PATH_STYLE S3_ACCESS_KEY_ID \
	S3_SECRET_ACCESS_KEY PREFIX KEY_FILE FILES KEEP DIR MAX_AGE; do
	n=$(grep -c "^MACHINATOR_HUB_BACKUP_$name=" "$conf/hub-backup.env")
	[ "$n" -eq 1 ] || fail "$name is not on exactly one line"
done

before=$(cksum "$conf/hub-backup.key" "$conf/hub-backup.env")
sh "$work/run.sh" /srv/other "$units" "$conf" >/dev/null
after=$(cksum "$conf/hub-backup.key" "$conf/hub-backup.env")
[ "$before" = "$after" ] || fail "a second run changed the key or the environment file"

# The refusals come before anything is installed, and before the root check, so they run as anyone.
refuse() {
	status=0
	msg=$(sh "$here/install.sh" hub --dir "$1" --with-backup 2>&1) || status=$?
	[ "$status" -ne 0 ] || fail "--dir '$1' was accepted"
	case "$msg" in *"$2"*) ;; *) fail "--dir '$1' was refused without '$2': $msg" ;; esac
}
refuse m '--dir must be an absolute path'
refuse /srv/a,b '--dir must not hold a comma'
refuse '/srv/a&b' '--dir must not hold | or &'
refuse '/srv/a|b' '--dir must not hold | or &'
refuse '/srv/a\b' '--dir must not hold whitespace, a quote, a backslash or $'
refuse '/srv/a b' '--dir must not hold whitespace, a quote, a backslash or $'
refuse 'a b' '--dir must not hold whitespace, a quote, a backslash or $'

calls=$(grep -c '^	\[ "\$with_backup" -eq 0 \] || install_hub_backup ' "$here/install.sh")
[ "$calls" -eq 1 ] || fail "install_hub_backup must be reached only through --with-backup"
# The .env cmd_hub writes, which the backup uploads: a re-run keeps every value it finds, and an .env from before
# the hub had a role of its own gains that role's password without any other value changing.
{
	echo 'set -eu'
	sed -n '/^have() {/p' "$here/install.sh"
	sed -n '/^gen_hex32() {/,/^}/p' "$here/install.sh"
	sed -n '/^gen_secrets_key() {/,/^}/p' "$here/install.sh"
	sed -n '/^write_hub_env() {/,/^}/p' "$here/install.sh"
	echo 'write_hub_env "$@"'
} >"$work/env.sh"
mkdir "$work/hub"
env="$work/hub/.env"
write_env() { sh "$work/env.sh" "$work/hub" v1.2.3 127.0.0.1:8080; }
value() { sed -n "s/^$1=//p" "$env"; }

write_env
[ "$(mode "$env")" = 600 ] || fail ".env is not mode 600"
for name in POSTGRES_PASSWORD POSTGRES_HUB_PASSWORD; do
	value "$name" | grep -qxE '[0-9a-f]{32}' || fail "a fresh .env has no $name of 32 hex characters"
done
[ "$(value MACHINATOR_SECRETS_KEY | wc -c | tr -d ' ')" = 45 ] || fail "a fresh .env has no secrets key of 32 bytes"
[ "$(value MACHINATOR_VERSION)" = 1.2.3 ] || fail "MACHINATOR_VERSION is not the image's tag, which has no v"
grep -qF 'name_template: "ghcr.io/blagojsk/machinator:{{ .Version }}"' "$here/../.goreleaser.yaml" ||
	fail "the hub's image is no longer tagged with the version without its v, which write_hub_env relies on"
[ "$(value POSTGRES_PASSWORD)" != "$(value POSTGRES_HUB_PASSWORD)" ] || fail "the two database passwords are one"
before=$(cat "$env")
write_env
[ "$(cat "$env")" = "$before" ] || fail "a re-run changed the .env"

printf '%s\n' '# ours' 'MACHINATOR_HUB_WEBHOOK=https://example.com/a?b=c&d=$e' 'POSTGRES_USER=other' >>"$env"
before=$(cat "$env")
write_env
[ "$(cat "$env")" = "$before" ] || fail "a re-run dropped or changed a line the operator added"

grep -v '^POSTGRES_HUB_PASSWORD=' "$env" >"$env.old"
mv "$env.old" "$env"
before=$(cat "$env")
write_env
value POSTGRES_HUB_PASSWORD | grep -qxE '[0-9a-f]{32}' || fail "an old .env did not gain POSTGRES_HUB_PASSWORD"
[ "$(grep -v '^POSTGRES_HUB_PASSWORD=' "$env")" = "$before" ] || fail "adding the hub password changed another value"

# A hub whose key was retired gets no new one, whether its line was emptied or deleted.
sed 's/^\(MACHINATOR_SECRETS_KEY=\).*/\1/' "$env" >"$env.old"
mv "$env.old" "$env"
before=$(cat "$env")
write_env 2>"$work/said"
grep -q 'has no MACHINATOR_SECRETS_KEY' "$work/said" || fail "a re-run without a secrets key does not say so"
[ "$(cat "$env")" = "$before" ] || fail "a re-run filled in an emptied secrets key or changed another value"
grep -v '^MACHINATOR_SECRETS_KEY=' "$env" >"$env.old"
mv "$env.old" "$env"
write_env 2>"$work/said"
grep -q 'has no MACHINATOR_SECRETS_KEY' "$work/said" || fail "a re-run without the secrets key's line does not say so"
[ "$(cat "$env")" = "$before" ] || fail "a re-run made a secrets key for an .env without the line"

calls=$(grep -c '^	write_hub_env "\$dir" "\$version" "\$listen"$' "$here/install.sh")
[ "$calls" -eq 1 ] || fail "cmd_hub must write its .env with write_hub_env"
echo "install_hub_backup: ok"
