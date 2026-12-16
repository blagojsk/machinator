#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="${CHECK_GORELEASER:-$here/check-goreleaser.sh}"
root=$(cd "$here/../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pass=0
fail=0

# check <name> <fixture> <expected exit> [text the error must carry]
check() {
  local name=$1 fixture=$2 want_rc=$3 want_err=${4:-} rc=0
  "$script" "$here/testdata/$fixture" "$root" > /dev/null 2> "$work/err" || rc=$?
  local err_ok=yes
  [ -z "$want_err" ] || grep -qF -- "$want_err" "$work/err" || err_ok=no
  if [ "$rc" = "$want_rc" ] && [ "$err_ok" = yes ]; then
    pass=$((pass + 1))
  else
    fail=$((fail + 1))
    echo "FAIL: $name (exit $rc, stderr: $(cat "$work/err"))"
  fi
}

check "the real configuration passes" goreleaser-ok.yaml 0
check "the repository's own configuration passes" ../../../.goreleaser.yaml 0
check "a Dockerfile that does not exist fails" goreleaser-missing-dockerfile.yaml 1 "Dockerfile.agent-renamed"
check "a manifest naming a misspelt image fails" goreleaser-misspelt-manifest.yaml 1 "machinator-agnet"
check "an agent with no dockers entries fails" goreleaser-no-agent-dockers.yaml 1 \
  "no dockers entry builds machinator-agent"
check "an extra file the build does not produce fails" goreleaser-wrong-extra-file.yaml 1 "linux-arm"
check "an agent with no manifests fails" goreleaser-no-agent-manifests.yaml 1 \
  "no docker_manifests entry named ghcr.io/blagojsk/machinator-agent:latest"
check "a misspelt manifest name fails" goreleaser-misspelt-agent-name.yaml 1 \
  "machinator-agnet:{{ .Version }} joins ghcr.io/blagojsk/machinator-agent:{{ .Version }}-amd64"
check "an agent manifest joining the hub's images fails" goreleaser-agent-joins-hub.yaml 1 \
  "machinator-agent:latest joins ghcr.io/blagojsk/machinator:{{ .Version }}-amd64, an image of another"
check "an agent manifest with amd64 only fails" goreleaser-agent-amd64-only.yaml 1 \
  "machinator-agent:latest does not join ghcr.io/blagojsk/machinator-agent:{{ .Version }}-arm64"
check "agent images built from the hub's Dockerfile fail" goreleaser-agent-wrong-dockerfile.yaml 1 \
  "is built from Dockerfile, not Dockerfile.agent"

echo "check-goreleaser: $pass passed, $fail failed"
[ "$fail" = 0 ]
