# Desktop app

The desktop app is Wickframe in personal mode, in its own window, for Windows,
macOS and Linux ([ADR-0009](../adr/0009-desktop-shell.md)). It has no accounts,
needs no terminal, and shows the same web UI as `wickframe serve` in a browser.
Releases after v0.4.0 attach it to
[GitHub Releases](https://github.com/amanuelmr/wickframe/releases) as
`wickframe-desktop_<version>_<os>_<arch>`: a zip for macOS and Windows, a
tar.gz for Linux.

## Download and verify

The archives are listed in the release's `checksums.txt`, which the release
workflow signs, and each has a provenance attestation, as the
[server binary](install.md#binary) does:

```bash
VERSION=0.5.0 OS=darwin ARCH=arm64 EXT=zip   # or linux/amd64 tar.gz, windows/amd64 zip, ...
base=https://github.com/amanuelmr/wickframe/releases/download/v$VERSION
curl -fLO "$base/wickframe-desktop_${VERSION}_${OS}_${ARCH}.$EXT" \
     -fLO "$base/checksums.txt" -fLO "$base/checksums.txt.sigstore.json"
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/amanuelmr/wickframe/.github/workflows/release.yml@refs/tags/v$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --ignore-missing -c checksums.txt
gh attestation verify "wickframe-desktop_${VERSION}_${OS}_${ARCH}.$EXT" --repo amanuelmr/wickframe
```

## Opening an unsigned app

The app is not signed with an Apple or Microsoft certificate, so each system
warns before the first start. The verification above is how to check it is the
file this repository's release workflow built.

**macOS.** Unzip it and move `Wickframe.app` to Applications. Without a
signature, macOS refuses to open a downloaded app, saying it is damaged or that
it cannot check it for malicious software. Remove the quarantine mark that the
browser put on the download, then open the app as usual:

```bash
xattr -dr com.apple.quarantine /Applications/Wickframe.app
```

**Windows.** Unzip it and run `wickframe-desktop.exe`. When SmartScreen says
"Windows protected your PC", choose **More info**, then **Run anyway**. The app
uses the Microsoft Edge WebView2 runtime, which Windows 11 and an up-to-date
Windows 10 include.

**Linux.** The app loads GTK 4 and WebKitGTK 6.0 from the system:

```bash
sudo apt install libgtk-4-1 libwebkitgtk-6.0-4   # Debian, Ubuntu
sudo dnf install gtk4 webkitgtk6.0                # Fedora
sudo pacman -S gtk4 webkitgtk-6.0                 # Arch
tar xzf wickframe-desktop_*_linux_amd64.tar.gz && ./wickframe-desktop
```

On some NVIDIA systems the window stays blank. Start the app with
`WEBKIT_DISABLE_DMABUF_RENDERER=1`, or if that is not enough,
`WEBKIT_DISABLE_COMPOSITING_MODE=1`. Both give up hardware-accelerated
drawing, so the app leaves them off.

## Using it

- **Closing the window keeps Wickframe running in the tray**, so alerts keep
  firing. **Open Wickframe** in the tray menu, or starting the app again, shows
  the window. **Quit** stops it as `wickframe serve` stops: notifications not
  yet delivered stay queued and go out at the next start.
  `wickframe-desktop --quit` quits a running app from a script.
- Only one copy runs at a time.
- Data is where `wickframe serve` keeps it by default:
  `~/Library/Application Support/Wickframe` on macOS,
  `%LocalAppData%\Wickframe` on Windows, and `$XDG_DATA_HOME/wickframe` (or
  `~/.local/share/wickframe`) on Linux. Don't run the app and `wickframe serve`
  on it at the same time.
- Settings come from `WICKFRAME_*` environment variables, as in the
  [configuration reference](configuration.md). The app reads no config file.
  For example, `WICKFRAME_SOURCES=kraken` chooses the first data source where
  Binance is not available.
- **Back up** the data directory with the app quit, or with
  [`wickframe backup`](install.md#backing-up). It holds `secret.key`, which
  seals the credentials of data sources, beside the database.
- **Upgrading**: there is no in-app updater yet. Quit the app, back up, then
  replace it with the new release.

## How it is protected

The app runs its server on `127.0.0.1`, on a port chosen at each start. Other
programs on the computer, and pages in a browser, can reach that port too, so
the server admits only the app's window (11-security T1):

- The window opens at a one-time address holding a 256-bit code that expires
  after 30 seconds. Using it gives the window a cookie with a secret made for
  this start, and the server refuses every request without it.
- The server answers only to its own address, `127.0.0.1:<port>`, so a website
  that points its own name at that address (DNS rebinding) reaches nothing.
- The window shows only Wickframe. Links to other sites, such as a data
  source's terms of use, open in the system browser.
