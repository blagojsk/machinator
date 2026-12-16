#!/usr/bin/env bash
# Usage: pr-record.sh <owner/repo> <pr> gate|round|disposition|dispositions|next-id|greenlight|greenlit|render|
# ready … — a PR's status block and events.
#
#   gate <sha> <exit> <seconds> [note] [--quick]     records a gate run; --quick marks only the quick part ran
#   round <sha> <findings-file> [--brief <file>] [--reviewer <id>]
#                                                    posts a review round, refused unless a gate passed at <sha> (or
#                                                    the head is <sha> plus clean merges of the base and passed); the
#                                                    file is "No findings." or only "- [id] blocking|should-fix|nit …"
#                                                    lines and "- <id> fixed|still open — …" verdicts on findings an
#                                                    earlier round raised; a finding id is never raised twice; a nit
#                                                    does not block ready; --brief attaches the reviewer's prompt,
#                                                    collapsed, and its hash; --reviewer names who reviewed
#   next-id                                          prints the next free finding id, F<n>
#   disposition <id> confirmed|rejected|deferred <reason> [fix-sha ...]
#                                                    a deferred reason must name its home: an issue (#12 or its URL)
#                                                    or an openspec task (openspec/changes/<name>/tasks.md)
#   dispositions <file>                              the same for many: rows "<id> TAB <kind> TAB <reason> TAB <fix
#                                                    shas, space-separated, or ->", all checked before any is posted
#   greenlight <sha> <words> [--by <who>] [--via <how>]
#                                                    records an approver's green light (default: the owner, in
#                                                    chat); refused unless the head is the PR head and `ready` holds
#   greenlit <sha>                                   read-only: exits 0 when an approver's green light is recorded for
#                                                    <sha>, the head, nothing since has withdrawn it, and `ready` holds
#   render                                           rewrites the status block from the PR head and recorded values
#   ready                                            exits 1 unless the head is gated, reviewed, clean and current
#                                                    with its base branch (and the default branch, when that differs)
#
# State lives on GitHub: the PR's comments are the record and the status block in the PR body displays it; ready,
# greenlight, greenlit and round also read the local clone, to see that a head is the reviewed commit plus clean
# merges of the base. A confirmed finding is closed by a fix sha; rejected and deferred close with their reason; a nit
# never blocks. gate, round, disposition(s), greenlight, greenlit and ready refuse a pull request that is not open. GH
# overrides the gh binary.
set -euo pipefail

GH=${GH:-gh}
BEGIN='<!-- pr-record:status -->'
END='<!-- /pr-record:status -->'
NL=$'\n'
verdict_form='^- ([A-Za-z0-9._-]+) (fixed|still open) — .+$'
if command -v shasum > /dev/null 2>&1; then hasher=(shasum -a 256); else hasher=(sha256sum); fi

die() { echo "pr-record: $1" >&2; exit "${2:-1}"; }
usage() {
  echo "usage: pr-record.sh <owner/repo> <pr> gate <sha> <exit> <seconds> [note] [--quick]" >&2
  echo "       pr-record.sh <owner/repo> <pr> round <sha> <findings-file> [--brief <file>] [--reviewer <id>]" >&2
  echo "       pr-record.sh <owner/repo> <pr> disposition <id> confirmed|rejected|deferred <reason> [fix-sha ...]" >&2
  echo "       pr-record.sh <owner/repo> <pr> dispositions <file>   (rows: id, kind, reason, fix shas or -; tabs)" >&2
  echo "       pr-record.sh <owner/repo> <pr> next-id" >&2
  echo "       pr-record.sh <owner/repo> <pr> greenlight <sha> <words> [--by <who>] [--via <how>]" >&2
  echo "       pr-record.sh <owner/repo> <pr> greenlit <sha>" >&2
  echo "       pr-record.sh <owner/repo> <pr> render|ready" >&2
  exit 64
}

[ "$#" -ge 3 ] || usage
repo=$1 pr=$2 cmd=$3
shift 3
[[ "$repo" =~ ^[^/[:space:]]+/[^/[:space:]]+$ ]] || die "bad repository '$repo' (want owner/repo)" 64
[[ "$pr" =~ ^[0-9]+$ ]] || die "bad pull request number '$pr'" 64

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# A read is tried up to 3 times, 2 s apart; a write is never repeated.
gh_read() {
  local i out
  for i in 1 2 3; do
    if out=$("$GH" "$@"); then
      [ -z "$out" ] || printf '%s\n' "$out"
      return 0
    fi
    [ "$i" = 3 ] || sleep 2
  done
  return 1
}

is_sha() { [[ "$1" =~ ^[0-9a-f]{7,40}$ ]]; }
is_int() { [[ "$1" =~ ^[0-9]+$ ]]; }
same() {
  [ -n "$1" ] && [ -n "$2" ] || return 1
  case "$1" in "$2"*) return 0 ;; esac
  case "$2" in "$1"*) return 0 ;; esac
  return 1
}

load_pr() {
  body=$(gh_read api "repos/$repo/pulls/$pr" --jq '.body // ""') || die "could not read the pull request"
  tip=$(gh_read api "repos/$repo/pulls/$pr" --jq .head.sha) \
    || die "could not read the pull request"
}

# Refuses a pull request that is closed or merged, before anything is written.
require_open() {
  local state
  state=$(gh_read api "repos/$repo/pulls/$pr" --jq .state) || die "could not read the pull request"
  [ "$state" = open ] || die "pull request #$pr is $state, not open; nothing was written"
}

status_block() {
  printf '%s\n' "$body" | tr -d '\r' | awk -v b="$BEGIN" -v e="$END" '$0 == b { f = 1 } f { print } $0 == e { f = 0 }'
}
# One line per event, in comment order: "R <sha>" a round, "O <id>" a blocking finding raised or reopened, "N <id>" a
# nit raised, "D <id> 0|1" a disposition (1 closes the finding), "G <sha> <code> <rest>" a gate run, "L <sha>" a green
# light. Finding ids are read only above
# the first "<details" line, so an attached brief never raises one.
events() {
  gh_read api "repos/$repo/issues/$pr/comments" --paginate --jq '.[] | .body | @base64' \
    | while IFS= read -r b64; do
        [ -n "$b64" ] || continue
        printf '%s' "$b64" | base64 --decode | tr -d '\r' > "$tmp/c"
        first=$(head -n 1 "$tmp/c" | tr -d '\r')
        case "$first" in
          "Review of "*)
            echo "R ${first#Review of }"
            awk -v dash='—' '
              /^<details/ { exit }
              match($0, /^- \[[A-Za-z0-9._-]+\]/) {
                id = substr($0, 4, RLENGTH - 4)
                print (substr($0, RLENGTH + 1) ~ /^ nit /) ? "N " id : "O " id
                next
              }
              $0 ~ ("^- [A-Za-z0-9._-]+ (fixed|still open) " dash " .+$") { if ($3 == "still") print "O " $2 }
            ' "$tmp/c"
            ;;
          "Disposition of "*)
            id=${first#Disposition of }
            kind=${id#*: }
            id=${id%%:*}
            closes=0
            case "$kind" in rejected | deferred) closes=1 ;; esac
            if [ "$kind" = confirmed ] && grep -Eq '^Fix: [0-9a-f]{7,40}$' "$tmp/c"; then closes=1; fi
            echo "D $id $closes"
            ;;
          "Green light for "*)
            if [[ "${first#Green light for }" =~ ^[0-9a-f]{7,40}$ ]]; then echo "L ${first#Green light for }"; fi
            ;;
          "Gate: "*)
            if [[ "$first" =~ ^Gate:\ ([0-9a-f]{7,40})\ exit\ ([0-9]+)\ in\ (.*)$ ]]; then
              echo "G ${BASH_REMATCH[1]} ${BASH_REMATCH[2]} ${BASH_REMATCH[3]}"
            fi
            ;;
        esac
      done
}

summary() {
  printf '%s\n' "$1" | awk '
    $1 == "R" { r++; rsha = $2; lit = "" } $1 == "O" { s[$2] = 1; lit = "" } $1 == "D" && $3 == 1 { s[$2] = 0 }
    $1 == "L" { lit = $2 }
    $1 == "G" {
      if ($3 != 0 || !(index($2, lit) == 1 || index(lit, $2) == 1)) lit = ""
      gsha = $2; gcode = $3; $1 = $2 = $3 = ""; gtext = substr($0, 4)
    }
    END {
      for (k in s) n += s[k]
      print "open " n + 0; print "rounds " r + 0; print "reviewed " rsha; print "gated " gsha
      print "code " gcode; print "lit " lit; print "gate " (gsha == "" ? "" : "exit " gcode " in " gtext)
    }'
}
# The next free finding id, from the events in $1.
next_free() {
  printf '%s\n' "$1" | awk '
    ($1 == "O" || $1 == "N") && $2 ~ /^F[0-9]+$/ { n = substr($2, 2) + 0; if (n > m) m = n }
    END { print "F" m + 1 }'
}
raised() { case "$NL$1$NL" in *"${NL}O $2${NL}"* | *"${NL}N $2${NL}"*) return 0 ;; *) return 1 ;; esac; }
gate_passed() {
  local t s c rest r=1
  while read -r t s c rest; do
    if [ "$t" = G ] && same "$s" "$2"; then if [ "$c" = 0 ]; then r=0; else r=1; fi; fi
  done <<< "$1"
  return "$r"
}
sum_get() { printf '%s\n' "$1" | awk -v k="$2" '$1 == k { sub(/^[^ ]+ ?/, ""); print; exit }'; }

check_markers() {
  local verdict
  verdict=$(printf '%s\n' "$body" | tr -d '\r' | awk -v b="$BEGIN" -v e="$END" '
    $0 == b { s++; if (!sl) sl = NR } $0 == e { n++; if (!el) el = NR }
    END { print (s == 0 && n == 0) || (s == 1 && n == 1 && sl < el) ? "ok" : "bad" }')
  [ "$verdict" = ok ] || die "the PR body needs exactly one start marker before one end marker, or none; fix it by hand"
}

save() {
  local ev sm lit
  ev=$(events) || die "could not read the pull request's comments"
  sm=$(summary "$ev")
  lit=$(sum_get "$sm" lit)
  same "$lit" "$tip" || lit=""
  {
    printf '%s\n' "$BEGIN" '**Review record** (generated by pr-record.sh; edits inside this block are overwritten)' ''
    printf '%s\n' '```' "tip=$tip" "gated=$(sum_get "$sm" gated)" "gate=$(sum_get "$sm" gate)" \
      "reviewed=$(sum_get "$sm" reviewed)" "open=$(sum_get "$sm" open)" "green-light=$lit" '```' "$END"
  } > "$tmp/block"
  check_markers
  if [ -n "$(status_block)" ]; then
    printf '%s\n' "$body" | awk -v bf="$tmp/block" -v b="$BEGIN" -v e="$END" '
      { l = $0; sub(/\r$/, "", l) }
      l == b && !done { while ((getline x < bf) > 0) print x; close(bf); done = 1; skip = 1; next }
      skip { if (l == e) skip = 0; next }
      { print }' > "$tmp/new"
  else
    { cat "$tmp/block"; if [ -n "$body" ]; then echo; printf '%s\n' "$body"; fi; } > "$tmp/new"
  fi
  "$GH" api -X PATCH "repos/$repo/pulls/$pr" -F body=@"$tmp/new" > /dev/null
}

post() { "$GH" api "repos/$repo/issues/$pr/comments" -F body=@"$tmp/comment" > /dev/null; }

valid_findings() {
  local line n=0 form='^- \[[A-Za-z0-9._-]+\] (blocking|should-fix|nit) .+$'
  [ "$(cat "$1")" != "No findings." ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    [ -n "${line//[[:space:]]/}" ] || continue
    [[ "$line" =~ $form ]] || [[ "$line" =~ $verdict_form ]] || return 1
    n=$((n + 1))
  done < "$1"
  [ "$n" -gt 0 ]
}

# Refuses a finding id an earlier round raised, one repeated within the file, two verdicts on one id, and a verdict
# on an id none raised; $ev holds the events.
check_round_ids() {
  local line id seen="" verdicts="" form='^- \[([A-Za-z0-9._-]+)\] '
  while IFS= read -r line || [ -n "$line" ]; do
    if [[ "$line" =~ $form ]]; then
      id=${BASH_REMATCH[1]}
      ! raised "$ev" "$id" \
        || die "finding id '$id' was raised by an earlier round; the next free id is $(next_free "$ev")"
      ! raised "$seen" "$id" \
        || die "finding id '$id' is raised twice in this round; the next free id is $(next_free "$ev$NL$seen")"
      seen="$seen${NL}N $id"
    elif [[ "$line" =~ $verdict_form ]]; then
      id=${BASH_REMATCH[1]}
      raised "$ev" "$id" || die "no review round has raised finding '$id', so a verdict on it is refused"
      case "$NL$verdicts$NL" in *"$NL$id$NL"*) die "finding '$id' has two verdicts in this round" ;; esac
      verdicts="$verdicts${NL}$id"
    fi
  done < "$1"
}

# Succeeds when $2 is $1 plus only clean merges of origin/$base_ref or origin/$def, leaving EQ_MERGES their count
# and EQ_REFS the branches they came from; EQ_UNCHECKED=1 when this directory could not tell (not a clone, a sha or a
# branch it needs unknown).
equivalent() {
  local y t cur parents p1 p2 mt src
  EQ_MERGES=0 EQ_REFS="" EQ_UNCHECKED=1
  y=$(git rev-parse --verify --quiet "$1^{commit}" 2> /dev/null) || return 1
  t=$(git rev-parse --verify --quiet "$2^{commit}" 2> /dev/null) || return 1
  git rev-parse --verify --quiet "origin/$base_ref^{commit}" > /dev/null 2>&1 || return 1
  EQ_UNCHECKED=0
  cur=$t
  while [ "$cur" != "$y" ]; do
    parents=$(git rev-list --parents -n 1 "$cur" 2> /dev/null) || return 1
    read -r _ p1 p2 extra <<< "$parents"
    [ -n "$p2" ] && [ -z "$extra" ] || return 1
    if git merge-base --is-ancestor "$p2" "origin/$base_ref" 2> /dev/null; then
      src=$base_ref
    elif [ -n "${def:-}" ] && [ "$def" != "$base_ref" ] \
      && ! git rev-parse --verify --quiet "origin/$def^{commit}" > /dev/null 2>&1; then
      EQ_UNCHECKED=1
      return 1
    elif [ -n "${def:-}" ] && git merge-base --is-ancestor "$p2" "origin/$def" 2> /dev/null; then
      src=$def
    else
      return 1
    fi
    mt=$(git merge-tree --write-tree "$p1" "$p2" 2> /dev/null) || return 1
    [ "${mt%%$'\n'*}" = "$(git rev-parse "$cur^{tree}" 2> /dev/null)" ] || return 1
    EQ_MERGES=$((EQ_MERGES + 1))
    case " $EQ_REFS " in *" $src "*) ;; *) EQ_REFS="$EQ_REFS $src" ;; esac
    cur=$p1
  done
}

# Refuses a malformed disposition. $1 prefixes the messages (a file row's position); the rest is id kind reason shas.
check_disposition() {
  local ctx=$1 id=$2 kind=$3 reason=$4 fix
  shift 4
  [[ "$id" =~ ^[A-Za-z0-9._-]+$ ]] || die "${ctx}bad finding id '$id'" 64
  case "$kind" in
    confirmed | rejected | deferred) ;;
    *) die "${ctx}disposition must be confirmed, rejected or deferred" 64 ;;
  esac
  [ -n "$reason" ] || die "${ctx}a disposition needs a reason" 64
  if [ "$kind" = deferred ]; then
    printf '%s\n' "$reason" | grep -Eq '#[0-9]+|https://github.com/[^/ ]+/[^/ ]+/issues/[0-9]+|openspec/changes/[^ ]+' \
      || die "${ctx}a deferred finding needs its home in the reason: an issue (#12 or its URL) or an openspec task \
(openspec/changes/<name>/tasks.md)" 64
  fi
  for fix in "$@"; do is_sha "$fix" || die "${ctx}bad fix sha '$fix'" 64; done
  case "$NL$reason" in *"${NL}Fix: "*) die "${ctx}a reason may not contain a line starting 'Fix: '" ;; esac
}

post_disposition() {
  local id=$1 kind=$2 reason=$3 fix
  shift 3
  printf 'Disposition of %s: %s\n\n%s\n' "$id" "$kind" "$reason" > "$tmp/comment"
  [ "$#" -eq 0 ] || printf '\n' >> "$tmp/comment"
  for fix in "$@"; do printf 'Fix: %s\n' "$fix" >> "$tmp/comment"; done
  post
}

norm_sha() {
  case "$tip" in "$1"*) echo "$tip" ;; *) echo "$1" ;; esac
}

# Sets def: master when the base is master, else the repository's default branch.
default_branch() {
  def=master
  [ "$base_ref" = master ] || def=$(gh_read api "repos/$repo" --jq .default_branch) \
    || die "could not read the default branch of $repo"
}

# Sets ev, gated, gate, reviewed, rounds, open, code, merges, mrefs and why (empty when the head may be
# green-lit).
check_ready() {
  local behind behind_def sm needs
  base_ref=$(gh_read api "repos/$repo/pulls/$pr" --jq .base.ref) \
    || die "could not read the pull request"
  behind=$(gh_read api "repos/$repo/compare/$base_ref...$tip" --jq .behind_by) \
    || die "could not compare the head with $base_ref"
  is_int "$behind" || die "could not compare the head with $base_ref"
  behind_def=0
  default_branch
  if [ -n "$def" ] && [ "$def" != "$base_ref" ]; then
    behind_def=$(gh_read api "repos/$repo/compare/$def...$tip" --jq .behind_by) \
      || die "could not compare the head with $def"
    is_int "$behind_def" || die "could not compare the head with $def"
  fi
  ev=$(events) || die "could not read the pull request's comments"
  sm=$(summary "$ev")
  gated=$(sum_get "$sm" gated) gate=$(sum_get "$sm" gate) reviewed=$(sum_get "$sm" reviewed)
  rounds=$(sum_get "$sm" rounds) open=$(sum_get "$sm" open) code=$(sum_get "$sm" code)
  why=""
  same "$tip" "$gated" || why="${why}- head ${tip} is not the gated commit (gated=${gated:-none})${NL}"
  merges="" mrefs="" EQ_UNCHECKED=0
  if ! same "$tip" "$reviewed"; then
    if [ -n "$reviewed" ] && equivalent "$reviewed" "$tip"; then
      merges=$EQ_MERGES mrefs=${EQ_REFS# }
      mrefs=${mrefs// / and }
    else
      why="${why}- head ${tip} is not the reviewed commit (reviewed=${reviewed:-none})${NL}"
      needs="origin/$base_ref"
      [ "$def" = "$base_ref" ] || needs="origin/$base_ref and origin/$def"
      [ "$EQ_UNCHECKED" = 0 ] || [ -z "$reviewed" ] || why="${why}- whether the head is the reviewed commit plus \
clean merges of $base_ref could not be checked here (run it in a clone that has both commits and $needs)${NL}"
    fi
  fi
  [ "$code" = 0 ] || why="${why}- the last gate did not pass (gate=${gate:-none})${NL}"
  [ "$open" = 0 ] || why="${why}- open findings: ${open}${NL}"
  [ "$behind" = 0 ] || why="${why}- $base_ref has $behind commit(s) not in head $tip; merge it in and gate again${NL}"
  [ "$behind_def" = 0 ] || why="${why}- $def, the default branch, has $behind_def commit(s) not in head $tip; \
merge it in and gate again${NL}"
}

refuse_unless_ready() {
  check_ready
  [ -z "$why" ] || { printf 'pr-record: not ready for a green light:\n%s' "$why" >&2; exit 1; }
}

case "$cmd" in
  gate)
    gargs=() quick=""
    for a in "$@"; do
      if [ "$a" = --quick ]; then quick=" (quick)"; else gargs+=("$a"); fi
    done
    set -- ${gargs[@]+"${gargs[@]}"}
    [ "$#" -ge 3 ] && [ "$#" -le 4 ] || usage
    is_sha "$1" || die "bad sha '$1'" 64
    is_int "$2" || die "exit code must be a number" 64
    is_int "$3" || die "seconds must be a number" 64
    require_open
    load_pr
    check_markers
    sha=$(norm_sha "$1")
    line="exit $2 in ${3}s on $(date -u +%Y-%m-%d)$quick"
    printf 'Gate: %s %s\n' "$sha" "$line" > "$tmp/comment"
    [ -z "${4:-}" ] || printf '\n%s\n' "$4" >> "$tmp/comment"
    post
    load_pr
    save
    ;;
  round)
    [ "$#" -ge 2 ] || usage
    rsha=$1 file=$2
    shift 2
    brief="" reviewer=""
    while [ "$#" -gt 0 ]; do
      [ "$#" -ge 2 ] || usage
      case "$1" in
        --brief) brief=$2 ;;
        --reviewer) reviewer=$2 ;;
        *) usage ;;
      esac
      shift 2
    done
    is_sha "$rsha" || die "bad sha '$rsha'" 64
    [ -f "$file" ] && [ -r "$file" ] || die "findings file '$file' is not a readable regular file"
    [ -z "$reviewer" ] || [[ "$reviewer" =~ ^[A-Za-z0-9._:-]+$ ]] || die "bad reviewer id '$reviewer'" 64
    if [ -n "$brief" ]; then
      [ -f "$brief" ] && [ -r "$brief" ] || die "brief file '$brief' is not a readable regular file"
      ! grep -qF '~~~~~~~~' "$brief" || die "the brief contains the fence '~~~~~~~~'; it cannot be attached"
    fi
    head -c 60001 "$file" > "$tmp/findings"
    [ -s "$tmp/findings" ] || die "findings file '$file' is empty"
    [ "$(wc -c < "$tmp/findings")" -le 60000 ] || die "findings file is too large for one comment"
    valid_findings "$tmp/findings" || die "findings must be exactly 'No findings.' or only \
'- [id] blocking|should-fix|nit …' lines and '- <id> fixed|still open — …' verdicts"
    require_open
    load_pr
    check_markers
    sha=$(norm_sha "$rsha")
    ev=$(events) || die "could not read the pull request's comments"
    if ! gate_passed "$ev" "$sha"; then
      ok=false
      if ! same "$sha" "$tip" && gate_passed "$ev" "$tip"; then
        base_ref=$(gh_read api "repos/$repo/pulls/$pr" --jq .base.ref) \
          || die "could not read the pull request"
        default_branch
        ! equivalent "$sha" "$tip" || ok=true
      fi
      [ "$ok" = true ] || die "no passing gate is recorded at $rsha; gate it first (gate-run.sh <repo> <branch> \
[--quick] --pr $pr)"
    fi
    check_round_ids "$tmp/findings"
    { printf 'Review of %s\n\n' "$sha"; cat "$tmp/findings"; } > "$tmp/comment"
    if [ -n "$reviewer" ] || [ -n "$brief" ]; then echo >> "$tmp/comment"; fi
    [ -z "$reviewer" ] || printf 'Reviewer: %s\n' "$reviewer" >> "$tmp/comment"
    if [ -n "$brief" ]; then
      {
        printf 'Brief: sha256 %s\n' "$("${hasher[@]}" "$brief" | cut -d' ' -f1)"
        printf '<details>\n<summary>Brief given to the reviewer</summary>\n\n~~~~~~~~text\n'
        cat "$brief"
        [ -z "$(tail -c 1 "$brief")" ] || echo
        printf '~~~~~~~~\n</details>\n'
      } >> "$tmp/comment"
    fi
    [ "$(wc -c < "$tmp/comment")" -le 65000 ] || die "the review comment would exceed 65000 bytes"
    post
    load_pr
    save
    ;;
  disposition)
    [ "$#" -ge 3 ] || usage
    id=$1 kind=$2 reason=$3
    shift 3
    check_disposition "" "$id" "$kind" "$reason" "$@"
    require_open
    ev=$(events) || die "could not read the pull request's comments"
    raised "$ev" "$id" || die "no review round has raised finding '$id'"
    load_pr
    check_markers
    post_disposition "$id" "$kind" "$reason" "$@"
    load_pr
    save
    if [ "$kind" = confirmed ] && [ "$#" -eq 0 ]; then
      echo "pr-record: $id confirmed and still open: record its fix sha"
    fi
    ;;
  dispositions)
    [ "$#" -eq 1 ] || usage
    [ -f "$1" ] && [ -r "$1" ] || die "dispositions file '$1' is not a readable regular file"
    rows=() ln=0 pending=()
    while IFS= read -r line || [ -n "$line" ]; do
      ln=$((ln + 1))
      line=${line%$'\r'}
      [ -n "${line//[[:space:]]/}" ] || continue
      tabs=${line//[^$'\t']/}
      [ "${#tabs}" -eq 3 ] || die "line $ln: want id, kind, reason and fix shas (or -), separated by tabs" 64
      rid=${line%%$'\t'*} rest=${line#*$'\t'}
      rkind=${rest%%$'\t'*} rest=${rest#*$'\t'}
      rreason=${rest%%$'\t'*} rfix=${rest#*$'\t'}
      [ "$rfix" != - ] || rfix=""
      read -ra fx <<< "$rfix" || true
      check_disposition "line $ln: " "$rid" "$rkind" "$rreason" ${fx[@]+"${fx[@]}"}
      rows+=("$line")
      if [ "$rkind" = confirmed ] && [ -z "$rfix" ]; then pending+=("$rid"); fi
    done < "$1"
    [ "${#rows[@]}" -gt 0 ] || die "dispositions file '$1' has no rows" 64
    require_open
    ev=$(events) || die "could not read the pull request's comments"
    ln=0
    for line in "${rows[@]}"; do
      ln=$((ln + 1))
      raised "$ev" "${line%%$'\t'*}" || die "no review round has raised finding '${line%%$'\t'*}'"
    done
    load_pr
    check_markers
    for line in "${rows[@]}"; do
      rid=${line%%$'\t'*} rest=${line#*$'\t'}
      rkind=${rest%%$'\t'*} rest=${rest#*$'\t'}
      rreason=${rest%%$'\t'*} rfix=${rest#*$'\t'}
      [ "$rfix" != - ] || rfix=""
      read -ra fx <<< "$rfix" || true
      post_disposition "$rid" "$rkind" "$rreason" ${fx[@]+"${fx[@]}"}
    done
    load_pr
    save
    for rid in ${pending[@]+"${pending[@]}"}; do
      echo "pr-record: $rid confirmed and still open: record its fix sha"
    done
    ;;
  next-id)
    [ "$#" -eq 0 ] || usage
    ev=$(events) || die "could not read the pull request's comments"
    next_free "$ev"
    ;;
  greenlight)
    [ "$#" -ge 2 ] || usage
    is_sha "$1" || die "bad sha '$1'" 64
    gsha=$1 words=$2 by=Owner via=chat
    shift 2
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --by) [ "$#" -ge 2 ] || usage; by=$2; shift 2 ;;
        --via) [ "$#" -ge 2 ] || usage; via=$2; shift 2 ;;
        *) usage ;;
      esac
    done
    [ -n "${words//[[:space:]]/}" ] || die "a green light needs the approver's words" 64
    case "$NL$words" in *"${NL}Fix: "*) die "the words may not contain a line starting 'Fix: '" 64 ;; esac
    for v in "$by" "$via"; do
      [ -n "${v//[[:space:]]/}" ] || die "--by and --via may not be blank" 64
      case "$v" in *"$NL"*) die "--by and --via are one line each" 64 ;; esac
    done
    set -- "$gsha"
    require_open
    load_pr
    check_markers
    same "$1" "$tip" || die "a green light names the head $tip"
    refuse_unless_ready
    printf 'Green light for %s\n\n%s, %s, %s: "%s"\n' "$tip" "$by" "$(date -u +%Y-%m-%d)" "$via" "$words" \
      > "$tmp/comment"
    post
    load_pr
    save
    echo "Green light recorded for $tip"
    ;;
  greenlit)
    [ "$#" -eq 1 ] || usage
    is_sha "$1" || die "bad sha '$1'" 64
    require_open
    load_pr
    same "$1" "$tip" || die "the head is $tip, not $1"
    refuse_unless_ready
    lit=$(sum_get "$(summary "$ev")" lit)
    same "$lit" "$tip" || die "no green light is recorded for $tip"
    echo "Green light recorded for $tip"
    ;;
  render)
    [ "$#" -eq 0 ] || usage
    load_pr
    save
    ;;
  ready)
    [ "$#" -eq 0 ] || usage
    require_open
    load_pr
    refuse_unless_ready
    branch=$(gh_read api "repos/$repo/pulls/$pr" --jq .head.ref) \
      || die "could not read the pull request"
    echo "Green light requested"
    echo "repo:          $repo"
    echo "pull request:  https://github.com/$repo/pull/$pr"
    echo "branch:        $branch"
    echo "tip:           $tip"
    echo "gate:          $gate (at $gated)"
    while read -r t s c rest; do
      if [ "$t" = G ] && [ "$c" != 0 ] && same "$s" "$gated"; then
        echo "gate history:  a gate at this commit failed before it passed (exit $c in $rest)"
      fi
    done <<< "$ev"
    if [ -n "$merges" ]; then
      echo "last reviewed: $reviewed (tip = $reviewed plus $merges clean merge(s) of $mrefs)"
    else
      echo "last reviewed: $reviewed after $rounds review round(s)"
    fi
    echo "Nothing was merged; the merge waits for an approver's yes, in chat or by an approving email."
    ;;
  *) usage ;;
esac
