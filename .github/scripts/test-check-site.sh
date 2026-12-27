#!/usr/bin/env bash
# Breaks a copy of the website one way at a time: check-site.sh passes the repository's own and refuses each copy.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

# check <name> <file the edit changes, or -> <perl edit> <expected exit> [text the error must carry]
check() {
  local name=$1 file=$2 edit=$3 want_rc=$4 want_err=${5:-} rc=0 ok=yes
  rm -rf "$work/copy" && mkdir "$work/copy"
  cp -R "$root/site" "$root/wrangler.jsonc" "$work/copy/"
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
check "a comment added to the redirects passes" site/_redirects 's/^/# note\n/' 0
check "publishing the repository's root fails" wrangler.jsonc 's|\./site|.|' 1 wrangler.jsonc
check "no answer for an unknown path fails" wrangler.jsonc 's|,\s*"not_found_handling": "404-page"||' 1 wrangler.jsonc
check "a script beside the assets fails" wrangler.jsonc 's|^\{|{ "main": "x.js",|' 1 wrangler.jsonc
check "a root that is not rewritten fails" site/_redirects 's|^/ /soon 200\n||m' 1 _redirects
check "a rule the spec does not name fails" site/_redirects 's|$|/x / 302\n|' 1 _redirects
check "a policy line removed fails" site/_headers 's/^.*base-uri.*\n//m' 1 _headers
check "another origin allowed fails" site/_headers "s/default-src 'self'/default-src */" 1 _headers
check "headers on one path only fail" site/_headers 's|^/\*|/soon|m' 1 _headers
check "an empty coming-soon page fails" site/soon.html 's/.*//s' 1 soon.html
check "an inline style fails" site/soon.html 's/<main/<main style="color:red"/' 1 soon.html
check "a style element fails" site/404.html 's|</head>|<style>p{}</style></head>|' 1 404.html
check "an inline script fails" site/404.html 's|</body>|<script>x()</script></body>|' 1 404.html
check "an event handler fails" site/404.html 's|<body>|<body onload="x()">|' 1 404.html
check "a form fails" site/soon.html 's|</main>|<form></form></main>|' 1 soon.html
check "a script from a file passes" site/404.html 's|</body>|<script src="/x.js"></script></body>|' 0

echo "check-site: $pass passed, $fail failed"
[ "$fail" = 0 ]
