# Contributing

Pairing, desktop configuration and credential storage can affect existing user accounts. Use temporary configuration directories, synthetic keys and a local test service. Describe the operating system and commands you tested, observed behavior, and steps needed to reproduce the change.

When changing installation or undo, exercise an existing configuration as well as a new one. Keep both [Chinese](README.md) and [English](README.en.md) instructions in sync. Follow the [security reporting process](SECURITY.md) for vulnerabilities.

Contributions to the helper use the [MIT License](LICENSE). Third-party dependencies retain their licenses. Official desktop installers and offline licenses are distributed under their publishers' terms.

### Signing a Windows release

The default `bash build.sh` produces unsigned Windows development packages. For a public signed build, use the reviewed release source, a publicly trusted code-signing certificate in a hardware or managed store, and [Jsign](https://ebourg.github.io/jsign/) on the macOS build host. Set `AIBJ_JSIGN_STORETYPE`, `AIBJ_JSIGN_KEYSTORE` and `AIBJ_JSIGN_ALIAS` for the provider and `AIBJ_JSIGN_TSA_URL` for its RFC 3161 timestamp service. If required, inject `AIBJ_JSIGN_STOREPASS` from the publisher's secret manager. Only the public certificate identity belongs in release notes.

1. Build from the release tag, or set `AIBJ_RELEASE_TAG` to the intended version during release preparation. Run `bash build.sh --sign-windows dist/signed`. The build signs the x64 and Arm64 helpers, then pins their checksum manifest in the native launcher. It signs the launcher and the optional PowerShell entry before creating the ZIP. The standalone download script pins the finished ZIP hash and receives its own signature before the build writes the final SHA256SUMS.
2. Copy the resulting files to a clean Windows machine under normal protection. From the reviewed checkout, run `.\scripts\verify-windows-release.ps1 -Output .\dist\signed -PublisherThumbprint <expected-thumbprint>` using the leaf certificate thumbprint obtained independently from the publisher. The check verifies Windows trust, the expected publisher and the timestamp on each executable and PowerShell script, and the complete ZIP digest.
3. Test the same final download with 360 enabled. If it is flagged, record the product and definitions version, detection name, flagged filename and SHA-256. After investigating the alert, the publisher can submit the final public file, release URL and source tag for vendor review. Keep personal data and credentials out of the report. [360 software false-positive appeals](https://fuwu.360.cn/shensu)

Publish only the checked bytes of that version and use their final hashes in the download page. Re-signing changes them. An Authenticode signature identifies the publisher. Reputation and security warnings remain decisions of Windows and the installed security software.

### Site downloads

The site's R2 download path is `https://aibj.me/downloads/connect/<tag>/<filename>`. Each generated bootstrap downloads its own platform's versioned ZIP and verifies its SHA-256. Untagged development builds accept a local ZIP with `--archive` on macOS or `-Archive` on Windows.

For the v0.1.5 migration, first compare the two archived ZIPs' hashes with the published v0.1.5 manifest. Render site-specific bootstraps into a separate directory using `bash scripts/render-bootstraps.sh v0.1.5 <verified-zip-directory> <new-output-directory>`. The original v0.1.5 release bootstraps still identify the GitHub archives. Record the site bootstraps' own final hashes alongside the original ZIP hashes and verify all four versioned site downloads before enabling their links.
