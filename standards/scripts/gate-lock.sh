#!/usr/bin/env bash
# Runs a gate while holding this machine's one gate lock, so heavy gates from different trees and repos queue instead
# of starving each other (timing tests fail under that load, not because of the change).
#
#   standards/scripts/gate-lock.sh make heavy
#
# The lock is a kernel flock on
# ${MACHINATOR_GATE_LOCK:-$HOME/.local/state/gate/gate.lock}, shared by every copy
# of this script and opened read-only so a sandboxed session can take an existing one. A perl parent that waits for
# the gate holds it: it goes when that parent goes, however it goes, and two waiters cannot both take it. The gate
# does not inherit the lock, so a process it leaves running cannot keep it. A call from inside a running gate (the
# holder is an ancestor) runs directly. An uncreatable lock exits 75; a fallback path would stop serialising.
set -euo pipefail

[ "$#" -gt 0 ] || { echo "usage: standards/scripts/gate-lock.sh <command> [args…]" >&2; exit 64; }

holder="${MACHINATOR_GATE_HELD:-}"
if [[ "$holder" =~ ^[0-9]+$ ]]; then
  pid=$$
  while [ "$pid" -gt 1 ]; do
    [ "$pid" = "$holder" ] && exec "$@"
    pid=$(ps -o ppid= -p "$pid" | tr -d ' ') || break
    [ -n "$pid" ] || break
  done
fi

lock="${MACHINATOR_GATE_LOCK:-$HOME/.local/state/gate/gate.lock}"
who="$(dirname "$lock")/gate.who"
if [ ! -e "$lock" ]; then
  mkdir -p "$(dirname "$lock")" 2> /dev/null || :
  : 2> /dev/null >> "$lock" || {
    echo "gate-lock: cannot create $lock; run: mkdir -p $(dirname "$lock") && touch $lock" >&2
    exit 75
  }
fi

exec perl -MFcntl=:flock -e '
  my ($lock, $who, @cmd) = @ARGV;
  my $fh;
  open($fh, "<", $lock) or open($fh, "+>>", $lock) or die "gate-lock: $lock: $!\n";
  unless (flock($fh, LOCK_EX | LOCK_NB)) {
    $!{EWOULDBLOCK} or die "gate-lock: $lock: $!\n";
    my $holder = "another gate\n";
    if (open(my $w, "<", $who)) { my $line = <$w>; $holder = $line if defined $line && $line ne "" }
    print STDERR "gate-lock: waiting for $holder";
    flock($fh, LOCK_EX) or die "gate-lock: $!\n";
  }
  if (open(my $w, ">", $who)) { print $w "pid $$: @cmd in $ENV{PWD}\n"; close $w }
  my $pid = fork() // die "gate-lock: fork: $!\n";
  if ($pid == 0) { $ENV{MACHINATOR_GATE_HELD} = getppid(); exec { $cmd[0] } @cmd or die "gate-lock: $cmd[0]: $!\n" }
  $SIG{$_} = sub { kill $_[0], $pid } for qw(INT TERM HUP);
  waitpid($pid, 0);
  if (open(my $w, ">", $who)) { close $w }
  exit($? & 127 ? 128 + ($? & 127) : $? >> 8);
' "$lock" "$who" "$@"
