#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 <existing-release-tag> <downloaded-assets-directory>" >&2
  exit 2
fi

release_tag=$1
asset_dir=$2
repository=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY must be set}
assets=(
  'SIXM.exe'
  'SIXM-client-v0.8.0-candidate.zip'
)
asset_paths=()

for asset in "${assets[@]}"; do
  path="$asset_dir/$asset"
  if [[ ! -s "$path" ]]; then
    echo "Missing or empty SIXM release asset: $path" >&2
    exit 1
  fi
  asset_paths+=("$path")
done

if ! existing_assets=$(gh release view "$release_tag" --repo "$repository" --json assets --jq '.assets[].name'); then
  echo "Release $release_tag was not found; refusing to create or modify a release." >&2
  exit 1
fi

for asset in "${assets[@]}"; do
  if grep -Fqx -- "$asset" <<< "$existing_assets"; then
    echo "Release $release_tag already contains $asset; refusing to overwrite it." >&2
    exit 1
  fi
done

# Intentionally omit --clobber. This appends only the two SIXM-named files;
# existing NSM and other release assets are left untouched.
gh release upload "$release_tag" "${asset_paths[@]}" --repo "$repository"
printf 'Appended SIXM.exe and SIXM-client-v0.8.0-candidate.zip to %s.\n' "$release_tag"
gh release view "$release_tag" --repo "$repository" --json url --jq '.url'
