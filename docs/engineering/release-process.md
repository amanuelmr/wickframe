# Release Process

| | |
|---|---|
| **Status** | Accepted |
| **Last reviewed** | 2026-11-14 |
| **Decision** | [ADR-0015](../adr/0015-supply-chain-and-release.md) |

## 1. Versioning

[SemVer 2.0.0](https://semver.org/). Tags are `vMAJOR.MINOR.PATCH`; pre-releases
are `vX.Y.Z-rc.N`. Before 1.0, breaking changes may land in minor versions and are
always listed under "Breaking changes" in the notes.

## 2. Release steps

1. **Freeze:** confirm all milestone issues are closed or moved; `main` is green
   including the nightly suites.
2. **Release candidate:** a maintainer creates a **signed** tag `vX.Y.Z-rc.1`
   on `main` and pushes it:

   ```bash
   git tag -s v0.1.0-rc.1 -m v0.1.0-rc.1 && git push origin v0.1.0-rc.1
   ```

   The release workflow runs the whole pipeline below, with three differences.
   The GitHub release is a **pre-release** and never the latest release, so
   links to the latest release keep pointing at the last final version. The
   image gets only its exact tag, `ghcr.io/amanuelmr/wickframe:0.1.0-rc.1`, and
   never `latest` or `0.1`, so the install guide's and Compose files' image tags
   never pull an rc. A failed rc is fixed on `main` and followed by `-rc.2`.
3. **Validation:** the release workflow's last job, `verify`, runs
   `scripts/verify-release.sh` on the tag, so a release that fails it leaves the
   run red. Running the workflow by hand with a `tag` verifies a published
   release again without rebuilding it, and the script also runs locally. It
   checks what users can check, and more:
   * the cosign signature of `checksums.txt` and the linux/amd64 archive's
     checksum and build provenance (`gh attestation verify`);
   * an SPDX SBOM next to every archive, and `openapi.yaml`;
   * the image's cosign signature, its build provenance and its attached SBOM;
   * for an rc, that the release is a pre-release, is not the latest release,
     and that the image's `latest` tag is not the rc.

   Then the upgrade test from the previous minor version (automatic), and the
   manual exploratory checklist (new features, onboarding on each operating
   system via the binaries and the container). It includes the desktop app's
   webviews, which CI's axe audit (Chromium only) doesn't reach: on WebView2,
   WKWebView and WebKitGTK, Tab through the chart route, pan and zoom by keyboard
   and with the View buttons, open the data table, and check the focus ring shows
   ([accessibility audit](../accessibility.md)).
4. **Final:** signed tag `vX.Y.Z` on the **same commit** as the validated rc
   (`git tag -s vX.Y.Z -m vX.Y.Z vX.Y.Z-rc.N^{}`). The release workflow builds
   again from that commit, rather than copying the rc's files, so the final
   release has its own signatures and provenance for its own tag, and verifies
   it as in step 3. With two tags on the commit, GoReleaser would pick either,
   so the workflow sets `GORELEASER_CURRENT_TAG` to the tag that started it,
   and CI's `release-config` job checks that it wins. v0.1.0 is the one
   exception: it is tagged on the merge commit of that fix rather than on
   v0.1.0-rc.1's commit, because a tag runs the workflow of its own commit, and
   v0.1.0-rc.1's does not set the variable. Only the workflow and docs differ
   from the rc; the code is the same. It:
   1. Builds the web UI (`pnpm build`) and embeds it.
   2. Runs `goreleaser release`: binaries for 5 targets, archives, `checksums.txt`,
      SBOMs (Syft, SPDX JSON), and a multi-arch image on distroless.
   3. Signs checksums and images with cosign (keyless, GitHub OIDC).
   4. Creates GitHub artifact attestations (build provenance) for binaries and
      images.
   5. Publishes the GitHub Release with notes generated from Conventional Commits,
      edited by hand into: Highlights, Breaking changes, Features, Fixes, Security,
      Upgrade notes.
   6. Publishes `api/openapi.yaml` as a release asset.
5. **Announce:** release notes, docs site version switch, and GitHub Discussions
   post.

### 2.1 Known issue: the v0.1.0-rc.1 image

The first v0.1.0 run released v0.1.0-rc.1 again, before `GORELEASER_CURRENT_TAG`
was set. It overwrote `ghcr.io/amanuelmr/wickframe:0.1.0-rc.1` with
`sha256:3e5447f6ad28e7be7df70007bb3c55b6c457ec7144ec529afe806c0b39bc4c9a`,
which has no provenance and is signed for the v0.1.0 tag, so verifying the rc
fails on its image. The validated rc image, signed and attested, is
`sha256:d945657f1a064c0a704b396bfc763d33c01038bbaa88d7f5be23a3fb2234ad30`: pull
it by digest. The rc's archives, checksums and signature are untouched.

## 3. Patch and security releases

* Bug-fix patches are cut from `main`. If `main` has moved on with unreleased
  breaking work, cut from a `release/vX.Y` branch, with fixes cherry-picked.
* Security fixes follow [SECURITY.md](../../SECURITY.md): fixed in a private
  security advisory fork, released as a patch, and published with an advisory
  (and a CVE when applicable) at the same time.

## 4. Supported versions

Before 1.0: only the **latest minor** receives fixes. After 1.0: the latest two
minor versions receive security fixes.

## 5. User verification

The [install guide](../guide/install.md) gives the commands that verify a
download: the cosign signature of `checksums.txt`, the archive's checksum, and
the build provenance of an archive or the image.
