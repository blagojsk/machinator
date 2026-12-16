#!/usr/bin/env bash
# Usage: check-columns.sh [base=origin/master] [max=120] — fails if an added line is over max characters.
set -euo pipefail

base=${1:-origin/master}
max=${2:-120}
[[ "$max" =~ ^[0-9]+$ ]] || { echo "check-columns: max must be a number" >&2; exit 2; }
git rev-parse --verify --quiet "${base}^{commit}" >/dev/null \
  || { echo "check-columns: unknown base $base" >&2; exit 2; }

diff_u0() { git -c core.quotepath=off diff -U0 --no-color --no-ext-diff --src-prefix=a/ --dst-prefix=b/ "$@"; }

# Perl, not awk: awk's length() counts bytes in some locales and Cyrillic text must count as characters.
{
  diff_u0 "$base...HEAD"
  diff_u0
  diff_u0 --cached
} | perl -e '
  use strict; use warnings; use Encode qw(decode);
  binmode STDOUT, ":encoding(UTF-8)";
  my $max = shift @ARGV;
  my $ext = qr{\.(?:ts|tsx|js|jsx|mjs|cjs|css|scss|json|lock|java|go|svg|html)$};
  my $owned = qr{$ext|(?:^|/)migrations/|(?:^|/)generated/|\.min\.|(?:^|/)mvnw(?:\.cmd)?$};
  my $md = qr{\.(?:md|markdown)$}i;
  my ($file, $skip, $ln, $in, $bad, %seen) = ("", 1, 0, 0, 0);
  while (my $raw = <STDIN>) {
    chomp $raw; $raw =~ s/\r$//;
    my $l = decode("UTF-8", $raw);
    if ($l =~ /^diff --git /) { $in = 0; next }
    if ($l =~ /^\@\@ -\S+ \+(\d+)/) { $ln = $1; $in = 1; next }
    if (!$in) {
      if ($l =~ m{^\+\+\+ (.*)$}) {
        ($file = $1) =~ s{\t$}{}; $file =~ s{^b/}{};
        $skip = ($file eq "/dev/null" || $file =~ $owned) ? 1 : 0;
      }
      next;
    }
    next unless substr($l, 0, 1) eq "+";
    my $len = length($l) - 1;
    my $table = $file =~ $md && $l =~ /^\+\s*\|/;
    if (!$skip && !$table && $len > $max && !$seen{"$file:$ln:$len"}++) {
      print "$file:$ln: $len characters\n"; $bad = 1;
    }
    $ln++;
  }
  exit $bad;
' "$max"
