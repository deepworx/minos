#!/usr/bin/env bash
# Collects what the licenses of the linked modules require in a release archive
# into third_party/licenses: every license text and NOTICE file, the license of
# the Go toolchain, and where to get the source of each module.
# GoReleaser runs it before a build. The output is never committed.
set -euo pipefail
cd "$(dirname "$0")/.."

# renovate: datasource=go depName=github.com/google/go-licenses/v2
GO_LICENSES_VERSION=v2.0.1
targets=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64)
out=third_party/licenses

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
rm -rf "$out"
mkdir -p "$out"

GOBIN=$tmp go install "github.com/google/go-licenses/v2@$GO_LICENSES_VERSION"
printf '%s' '{{range .}}{{.Name}}{{"\t"}}{{.LicenseName}}{{"\t"}}{{.LicensePath}}{{"\n"}}{{end}}' >"$tmp/report.tmpl"

collect() {
  local name=${1/\//-}
  export GOOS=${1%/*} GOARCH=${1#*/} CGO_ENABLED=0
  if ! "$tmp/go-licenses" report ./cmd/minos --ignore github.com/deepworx/minos \
    --template "$tmp/report.tmpl" >"$tmp/$name.licenses" 2>"$tmp/$name.log"; then
    cat "$tmp/$name.log" >&2
    return 1
  fi
  go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Version}}{{"\t"}}{{.Dir}}{{end}}{{end}}' \
    ./cmd/minos >"$tmp/$name.modules"
}
pids=()
for target in "${targets[@]}"; do
  collect "$target" &
  pids+=($!)
done
for pid in "${pids[@]}"; do wait "$pid"; done
sort -u "$tmp"/*.licenses >"$tmp/licenses"
sort -u "$tmp"/*.modules | sed '/^$/d' >"$tmp/modules"

while IFS=$'\t' read -r name license path; do
  if [[ $license == Unknown || $path == Unknown ]]; then
    echo "error: no known license for $name" >&2
    exit 1
  fi
  mkdir -p "$out/$name"
  install -m 644 "$path" "$out/$name/"
done <"$tmp/licenses"

{
  echo "Modules linked into minos and where to get their source. All are unmodified."
  echo
  while IFS=$'\t' read -r module version dir; do
    for notice in "$dir"/NOTICE*; do
      [[ -f $notice ]] || continue
      mkdir -p "$out/$module"
      install -m 644 "$notice" "$out/$module/"
    done
    # The module proxy escapes an upper-case letter as "!" and the lower-case one.
    escaped=$(perl -pe 's/([A-Z])/!\l$1/g' <<<"$module")
    echo "$module $version https://proxy.golang.org/$escaped/@v/$version.zip"
  done <"$tmp/modules"
} >"$out/SOURCES.txt"

mkdir -p "$out/go"
install -m 644 "$(go env GOROOT)/LICENSE" "$out/go/"
echo "$(wc -l <"$tmp/modules") modules, $(find "$out" -type f | wc -l) files in $out"
