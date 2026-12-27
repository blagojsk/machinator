#!/usr/bin/env bash
# Checks what no build would notice in the website: what Cloudflare publishes, its redirects and its headers.
#   check-site.sh [root]
# But for comments and blank lines, wrangler.jsonc, site/_redirects and site/_headers are, word for word, what
# openspec/specs/website/spec.md says, with any compatibility date; the two pages they serve are there.
set -euo pipefail

cd "${1:-.}"
errs=0
bad() { echo "check-site: $1" >&2; errs=1; }

# same <file> <comment mark>: standard input is what the file must hold.
same() {
  local want have
  want=$(cat)
  have=$(grep -vE "^[[:space:]]*($2|\$)" "$1" |
    sed -E 's/^(  "compatibility_date": )"[0-9]{4}-[0-9]{2}-[0-9]{2}",$/\1"<date>",/') || true
  [ "$have" = "$want" ] || bad "$1 does not hold what openspec/specs/website/spec.md says"
}

same wrangler.jsonc // <<'END'
{
  "name": "machinator-io",
  "compatibility_date": "<date>",
  "assets": {
    "directory": "./site",
    "not_found_handling": "404-page"
  }
}
END

same site/_redirects '#' <<'END'
/ /soon 200
/index.html / 302
END

same site/_headers '#' <<'END'
/*
  X-Content-Type-Options: nosniff
  Referrer-Policy: strict-origin-when-cross-origin
  Content-Security-Policy: default-src 'self'; style-src 'self' fonts.googleapis.com; font-src fonts.gstatic.com
  Content-Security-Policy: base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'
END

for page in soon.html 404.html; do
  [ -s "site/$page" ] || bad "site/$page is missing or empty"
done

exit "$errs"
