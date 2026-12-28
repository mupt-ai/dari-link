# Releasing

This repository is published from the private Dari monorepo, where it lives
under `dari-link/`. A Dari Mono release, `vX.Y.Z`, pushes the same tag to
[dari](https://github.com/mupt-ai/dari) and then here, where
[`release.yml`](.github/workflows/release.yml) runs:

- **dlink** publishes the `dlink` archives for macOS, Linux, and Windows, their
  checksum file, and `install.sh`.
- **windows-app** and **macos-app** wait for dari's release of the same version,
  bundle its `dari` with `dlink`, and attach `Dari-windows-<amd64|arm64>.zip` and
  `Dari-macos.zip`.
- On stable tags, **macos-app** signs what installed apps update from:
  `appcast.xml` (Sparkle) for the Mac, and `dari-link-update.txt` for Windows. An
  app installs nothing whose signature it cannot verify.

## One-time setup

- Secrets: `MACOS_CERT_P12`, `MACOS_CERT_PASSWORD`, `MACOS_NOTARY_APPLE_ID`,
  `MACOS_NOTARY_PASSWORD`, `MACOS_NOTARY_TEAM_ID`, and `SPARKLE_PRIVATE_KEY`, the
  same key dari signs with: `macos/Info.plist` and `internal/update` hold its
  public half.
- Environment `windows-signing`, limited to `v*` tags, with the variables
  `WINDOWS_SIGNING`, `WINDOWS_SIGNING_ACCOUNT`, `WINDOWS_SIGNING_PROFILE`,
  `WINDOWS_SIGNING_ENDPOINT`, `AZURE_CLIENT_ID`, `AZURE_TENANT_ID`, and
  `AZURE_SUBSCRIPTION_ID`, and an Azure federated credential that trusts this
  repository's environment.
