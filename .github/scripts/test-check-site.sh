#!/usr/bin/env bash
# Breaks a copy of the website one way at a time: check-site.sh passes the repository's own and refuses each copy.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
spec=openspec/specs/website/spec.md
pass=0
fail=0

# check <name> <file the edit changes, or -> <perl edit> <expected exit> [text the error must carry]
check() {
  local name=$1 file=$2 edit=$3 want_rc=$4 want_err=${5:-} rc=0 ok=yes
  rm -rf "$work/copy" && mkdir "$work/copy"
  cp -R "$root/site" "$root/wrangler.jsonc" "$work/copy/"
  mkdir -p "$work/copy/$(dirname "$spec")" && cp "$root/$spec" "$work/copy/$spec"
  if [ "$file" != - ]; then
    perl -0pi -e "$edit" "$work/copy/$file"
    if [ -e "$root/$file" ] && cmp -s "$root/$file" "$work/copy/$file"; then ok=no; fi
  fi
  "$here/check-site.sh" "$work/copy" > /dev/null 2> "$work/err" || rc=$?
  [ "$rc" = "$want_rc" ] || ok=no
  [ -z "$want_err" ] || grep -qF -- "$want_err" "$work/err" || ok=no
  if [ "$ok" = yes ]; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL: $name (exit $rc, stderr: $(cat "$work/err"))"
  fi
}

check "the repository's own website passes" - "" 0
check "a comment in the redirects passes" site/_redirects 's/\A/# note\n/' 0
check "a comment in the Worker's settings passes" wrangler.jsonc 's|\A|// note\n|' 0
check "another compatibility date fails" wrangler.jsonc 's/2026-12-16/2027-01-31/' 1 wrangler.jsonc
check "a setting commented out fails" wrangler.jsonc 's|^(\s*"directory")|// $1|m' 1 wrangler.jsonc
check "publishing the repository's root fails" wrangler.jsonc 's|\./site|.|' 1 wrangler.jsonc
check "a space inside the directory fails" wrangler.jsonc 's|\./site|. /site|' 1 wrangler.jsonc
check "no answer for an unknown path fails" wrangler.jsonc 's|,\s*"not_found_handling": "404-page"||' 1 wrangler.jsonc
check "a script beside the assets fails" wrangler.jsonc 's|\A\{\n|{\n  "main": "x.js",\n|' 1 wrangler.jsonc
check "a root that is not rewritten fails" site/_redirects 's|^/ /soon 200\n||m' 1 _redirects
check "a rule the spec does not name fails" site/_redirects 's|\z|/x / 302\n|' 1 _redirects
check "a policy line removed fails" site/_headers 's/^.*base-uri.*\n//m' 1 _headers
check "another origin allowed fails" site/_headers "s/default-src 'self'/default-src */" 1 _headers
check "headers on one path only fail" site/_headers 's|^/\*|/soon|m' 1 _headers
check "a header the spec does not name fails" site/_headers 's|\z|  X-Other: y\n|' 1 _headers
check "a spec that says something else fails" "$spec" 's|^/index.html / 302\n||m' 1 _redirects
check "a spec without the block fails" "$spec" 's/^```site\/_headers$/```/m' 1 "one code block named site/_headers"
check "a spec with the block twice fails" "$spec" 's|\z|\n```site/_redirects\n/x /y 302\n```\n|' 1 \
  "one code block named site/_redirects"
check "a comment in the spec's block passes" "$spec" 's|^(/ /soon 200)$|# note\n\n$1|m' 0
check "an empty coming-soon page fails" site/soon.html 's/.*//s' 1 soon.html
check "an empty 404 page fails" site/404.html 's/.*//s' 1 404.html

echo "check-site: $pass passed, $fail failed"
[ "$fail" = 0 ]
