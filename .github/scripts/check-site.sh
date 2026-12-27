#!/usr/bin/env bash
# Checks what no build would notice in the website: what Cloudflare publishes, its redirects and its headers.
#   check-site.sh [root]
# wrangler.jsonc publishes site/ and nothing else; site/_redirects and site/_headers hold exactly the rules of
# openspec/specs/website/spec.md; no page carries a form, or an inline style or script, which the policy blocks.
set -euo pipefail

cd "${1:-.}"
errs=0
bad() { echo "check-site: $1" >&2; errs=1; }
rules() { grep -vE '^[[:space:]]*(#|$)' "$1" || true; }

want='^\{"name":"machinator-io","compatibility_date":"[0-9]{4}-[0-9]{2}-[0-9]{2}",'
want+='"assets":\{"directory":"\./site","not_found_handling":"404-page"\}\}$'
[[ "$(tr -d ' \t\n' < wrangler.jsonc)" =~ $want ]] ||
  bad "wrangler.jsonc holds more, less or other than a name, a date, ./site as the assets and 404-page"

[ "$(rules site/_redirects)" = "/ /soon 200
/index.html / 302" ] || bad "site/_redirects holds other rules than the spec's two"

[ "$(rules site/_headers)" = "/*
  X-Content-Type-Options: nosniff
  Referrer-Policy: strict-origin-when-cross-origin
  Content-Security-Policy: default-src 'self'; style-src 'self' fonts.googleapis.com; font-src fonts.gstatic.com
  Content-Security-Policy: base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'" ] ||
  bad "site/_headers holds other headers than the spec's four, on every path"

for page in soon.html 404.html; do
  [ -s "site/$page" ] || bad "site/$page is missing or empty"
done
while IFS= read -r page; do
  # One line, so a tag that spans lines is seen whole.
  html=$(tr '\n\t' '  ' < "$page")
  if grep -qiE '<(style|form)[ >]|<[^>]* style *=|<[^>]* on[a-z]+ *=' <<< "$html" ||
    grep -oiE '<script[^>]*>' <<< "$html" | grep -qviE ' src *='; then
    bad "$page carries a form, or an inline style or script"
  fi
done < <(find site -name '*.html')

exit "$errs"
