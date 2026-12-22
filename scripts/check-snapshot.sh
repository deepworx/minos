#!/usr/bin/env bash
# Checks what "goreleaser release --snapshot --clean" left in dist/: an archive
# per platform with all required files, and checksums that match.
set -euo pipefail
cd "$(dirname "$0")/../dist"

fail() {
  echo "error: $*" >&2
  exit 1
}

archives=(minos_*.tar.gz)
version=${archives[0]#minos_}
version=${version%%_*}
want=()
for platform in darwin_amd64 darwin_arm64 linux_amd64 linux_arm64; do
  want+=("minos_${version}_$platform.tar.gz")
done
[[ ${archives[*]} == "${want[*]}" ]] || fail "archives are ${archives[*]}, want ${want[*]}"

for archive in "${archives[@]}"; do
  files=$(tar -tzf "$archive")
  for file in minos LICENSE README.md third_party/talhelper/LICENSE third_party/licenses/go/LICENSE \
    third_party/licenses/google.golang.org/grpc/{LICENSE,NOTICE.txt}; do
    grep -qxF "$file" <<<"$files" || fail "$archive lacks $file"
  done
  sources=$(tar -xzOf "$archive" third_party/licenses/SOURCES.txt)
  grep -q '^github.com/siderolabs/talos v.* https://' <<<"$sources" || fail "$archive does not name the source of its modules"
done

checksums=minos_${version}_checksums.txt
[[ $(awk '{print $2}' "$checksums" | sort) == "$(printf '%s\n' "${archives[@]}" | sort)" ]] || fail "$checksums does not list exactly the archives"
sha256sum --check --quiet "$checksums"

if [[ $(uname -sm) == "Linux x86_64" ]]; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  tar -xzf "minos_${version}_linux_amd64.tar.gz" -C "$tmp" minos
  reported=$("$tmp/minos" --version | head -n 1)
  [[ $reported == "minos $version" ]] || fail "the binary reports '$reported', want 'minos $version'"
fi
echo "${#archives[@]} archives of $version are complete"
