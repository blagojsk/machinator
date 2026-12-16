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
echo "install_hub_backup: ok"
