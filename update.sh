#!/usr/bin/env bash
# Copies the identity data of a crossplane-external-names release into data/.
# Usage: ./update.sh [tag]   (default: the release named in data/SOURCE; "latest": the newest one)
set -euo pipefail
cd "$(dirname "$0")"

repo=efekaya-devops/crossplane-external-names
tag=${1:-$(cut -d' ' -f2 data/SOURCE)}
if [ "$tag" = latest ]; then
  tag=$(git ls-remote --tags --refs --sort=-v:refname "https://github.com/$repo" 'v*' |
    sed 's|.*refs/tags/||' | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sed -n 1p)
fi
[ -n "$tag" ] || { echo "no release found" >&2; exit 1; }

for p in azure aws gcp; do
  curl -fsSL "https://raw.githubusercontent.com/$repo/$tag/data/$p.json" -o "data/$p.json"
done
echo "crossplane-external-names $tag" > data/SOURCE
