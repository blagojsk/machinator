#!/usr/bin/env bash
# Checks what no build would notice in the website: what Cloudflare publishes, its redirects and its headers.
#   check-site.sh [root]
# openspec/specs/website/spec.md holds the text of wrangler.jsonc, site/_redirects and site/_headers, each in a code
# block named after its file. A file is that text, plus blank lines and comment lines (`//` in the first, `#` in the
# others). The two pages the rules serve are there.
set -euo pipefail

cd "${1:-.}"
spec=openspec/specs/website/spec.md
errs=0
bad() { echo "check-site: $1" >&2; errs=1; }

# same <file> <comment mark>
same() {
  local want have ignored="^[[:space:]]*($2|\$)"
  [ "$(grep -cxF "\`\`\`$1" "$spec")" = 1 ] || { bad "$spec does not hold one code block named $1"; return; }
  want=$(awk -v open="\`\`\`$1" '$0 == "```" { on = 0 } on; $0 == open { on = 1 }' "$spec" |
    grep -vE "$ignored") || true
  have=$(grep -vE "$ignored" "$1") || true
  [ "$have" = "$want" ] || bad "$1 does not hold what $spec says"
}
same wrangler.jsonc //
same site/_redirects '#'
same site/_headers '#'

for page in soon.html 404.html; do
  [ -s "site/$page" ] || bad "site/$page is missing or empty"
done

exit "$errs"
