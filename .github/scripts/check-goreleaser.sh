#!/usr/bin/env bash
# Checks what `goreleaser check` does not: that every Docker image the release promises can be built and joined.
#   check-goreleaser.sh [config [root]]
# Each `dockers` entry names a Dockerfile that exists under root and carries the binary of its own architecture;
# each image has an amd64 and an arm64 entry; the machinator-agent entries build Dockerfile.agent and the machinator
# entries Dockerfile; each of the two repositories has a :{{ .Version }} and a :latest manifest, which joins exactly
# that repository's amd64 and arm64 images.
set -euo pipefail

config=${1:-.goreleaser.yaml}
root=${2:-.}
repo=ghcr.io/blagojsk

awk -v root="$root" -v repo="$repo" '
function unq(s) { sub(/^[ \t]*-?[ \t]*/, "", s); sub(/[ \t]*$/, "", s); gsub(/"/, "", s); return s }
function repoof(s) { return substr(s, 1, index(s, ":") - 1) }
function bad(msg) { print "check-goreleaser: " msg > "/dev/stderr"; errs++ }
function endentry(   arch, n) {
  if (!inentry) return
  if (dockerfile == "") bad(entry ": no dockerfile")
  else if (system("test -f \"" root "/" dockerfile "\"") != 0) bad(entry ": dockerfile " dockerfile " does not exist")
  if (nimg == 0) bad(entry ": no image_templates")
  for (i = 1; i <= nimg; i++) {
    n = split(img[i], p, "-"); arch = p[n]
    r = repoof(img[i])
    wantfile = (r == repo "/machinator-agent") ? "Dockerfile.agent" : (r == repo "/machinator") ? "Dockerfile" : ""
    if (wantfile != "" && dockerfile != wantfile)
      bad(entry ": image " img[i] " is built from " dockerfile ", not " wantfile)
    built[img[i]] = 1
    covered[r " " arch] = 1
    want = "dist/machinator-linux-" arch
    if (nextra == 0) bad(entry ": no extra_files")
    for (j = 1; j <= nextra; j++)
      if (extra[j] != want) bad(entry ": extra_files " extra[j] " is not " want)
  }
  inentry = 0
}
function endman(   i, r, tag, want) {
  if (!inman) return
  inman = 0
  nman++
  tag = substr(mname, length(repoof(mname)) + 2)
  r = repoof(mname)
  seen[r " " tag]++
  for (i = 1; i <= mn; i++) {
    if (!(mimg[i] in built)) bad("docker_manifests image " mimg[i] " is not an image any dockers entry builds")
    if (repoof(mimg[i]) != r) bad("manifest " mname " joins " mimg[i] ", an image of another repository")
  }
  for (i = 1; i <= 2; i++) {
    want = r ":{{ .Version }}-" ((i == 1) ? "amd64" : "arm64")
    if (!inlist(want)) bad("manifest " mname " does not join " want)
  }
  if (mn != 2) bad("manifest " mname " joins " mn " images, want exactly its amd64 and arm64 images")
}
function inlist(want,   i) { for (i = 1; i <= mn; i++) if (mimg[i] == want) return 1; return 0 }
/^[A-Za-z_]+:/ { endentry(); endman(); section = $1; sub(/:.*/, "", section); next }
section == "dockers" && /^  - / {
  endentry(); inentry = 1; dockerfile = ""; nimg = 0; nextra = 0; key = ""
  entry = unq(substr($0, 4)); sub(/^id: */, "", entry)
}
section == "dockers" && /^    [a-z_]+:/ {
  key = $1; sub(/:.*/, "", key)
  if (key == "dockerfile") { dockerfile = $0; sub(/^[^:]*:/, "", dockerfile); dockerfile = unq(dockerfile) }
  next
}
section == "dockers" && /^      - / {
  if (key == "image_templates") img[++nimg] = unq($0)
  if (key == "extra_files") extra[++nextra] = unq($0)
  next
}
section == "docker_manifests" && /^  - / {
  endman(); inman = 1; mname = ""; mn = 0
  if ($0 ~ /name_template:/) { mname = $0; sub(/^[^:]*name_template:/, "", mname); mname = unq(mname) }
}
section == "docker_manifests" && /^    name_template:/ { mname = $0; sub(/^[^:]*:/, "", mname); mname = unq(mname) }
section == "docker_manifests" && /^      - / { mimg[++mn] = unq($0) }
END {
  endentry()
  split("machinator machinator-agent", names, " ")
  for (k = 1; k <= 2; k++)
    for (a = 1; a <= 2; a++) {
      arch = (a == 1) ? "amd64" : "arm64"
      if (!((repo "/" names[k] " " arch) in covered)) bad("no dockers entry builds " names[k] " for " arch)
    }
  endman()
  for (k = 1; k <= 2; k++)
    for (a = 1; a <= 2; a++) {
      tag = (a == 1) ? "{{ .Version }}" : "latest"
      if (!((repo "/" names[k] " " tag) in seen)) bad("no docker_manifests entry named " repo "/" names[k] ":" tag)
    }
  if (errs) exit 1
}
' "$config"
