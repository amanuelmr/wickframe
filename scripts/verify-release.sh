#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only

# Verifies the published release for the tag in $1, as release-process §2 says:
# the cosign signature of checksums.txt, the linux/amd64 archive's checksum and
# provenance, an SBOM for every archive, the OpenAPI document, the image's
# signature, provenance and SBOM, and the Helm chart's signature. For a
# vX.Y.Z-rc.N tag it also checks that the release is a pre-release, is not
# the latest release, and that the image's latest tag is not the rc. The
# release workflow runs it after publishing; by hand it needs gh (signed in),
# cosign, docker and jq.
set -euo pipefail

tag=$1
version=${tag#v}
repo=amanuelmr/wickframe
image=ghcr.io/$repo:$version
identity=https://github.com/$repo/.github/workflows/release.yml@refs/tags/$tag
issuer=https://token.actions.githubusercontent.com
archive=wickframe_${version}_linux_amd64.tar.gz

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"

gh release download "$tag" --repo "$repo" \
  -p checksums.txt -p checksums.txt.sigstore.json -p "$archive"
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "$identity" --certificate-oidc-issuer "$issuer"
sha256=(sha256sum)
command -v sha256sum >/dev/null || sha256=(shasum -a 256)
grep " $archive\$" checksums.txt | "${sha256[@]}" -c -
gh attestation verify "$archive" --repo "$repo"

assets=$(gh release view "$tag" --repo "$repo" --json assets --jq '.assets[].name')
grep -qx openapi.yaml <<<"$assets" || { echo "no openapi.yaml in $tag" >&2; exit 1; }
for a in $(grep -E '\.(tar\.gz|zip)$' <<<"$assets"); do
  grep -qx "$a.sbom.json" <<<"$assets" || { echo "no SBOM for $a" >&2; exit 1; }
done

cosign verify "$image" --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" >/dev/null
gh attestation verify "oci://$image" --repo "$repo"
cosign verify "ghcr.io/${repo%/*}/charts/wickframe:$version" --certificate-identity "$identity" --certificate-oidc-issuer "$issuer" >/dev/null
docker buildx imagetools inspect "$image" --format '{{json .SBOM}}' | jq -e 'length > 0' >/dev/null ||
  { echo "no SBOM attached to $image" >&2; exit 1; }

if [[ $tag == *-rc.* ]]; then
  [[ $(gh release view "$tag" --repo "$repo" --json isPrerelease --jq .isPrerelease) == true ]] ||
    { echo "$tag is not a pre-release" >&2; exit 1; }
  latest=$(gh api "repos/$repo/releases/latest" --jq .tag_name 2>/dev/null || true)
  [[ $latest != "$tag" ]] || { echo "$tag is the latest release" >&2; exit 1; }
  digest() { docker buildx imagetools inspect "$1" --format '{{json .Manifest}}' 2>/dev/null | jq -r .digest; }
  [[ $(digest "ghcr.io/$repo:latest") != "$(digest "$image")" ]] ||
    { echo "ghcr.io/$repo:latest is $tag" >&2; exit 1; }
fi
echo "$tag verified"
