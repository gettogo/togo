# Security policy

## Reporting a vulnerability

Report vulnerabilities privately by emailing [security@togoapp.dev](mailto:security@togoapp.dev). Keep vulnerability details out of the public issue tracker.

Include what you found, how to reproduce it, and what an attacker gains. You will get an acknowledgement within a few days, and we will agree a disclosure date with you once a fix is ready. We credit reporters in the advisory unless you ask us not to.

## Scope

- The `togo` helper and its daemon (`helper/`)
- The push relay (`relay/`), including the answer mailbox
- The iOS, iPadOS and watchOS app and its extensions (`apps/ios`, `packages/`)
- The install script (`scripts/install.sh`) and `togo update`
- Release signing: the minisign signature over `SHA256SUMS` and the macOS code signature

Bugs in tmux, Mosh, OpenSSH, Apple's platforms or the agents themselves belong upstream, though we want to hear if Togo makes them worse. The threat model in [docs/security.md](docs/security.md) lists the limits we already know about.

## Supported versions

Only the latest releases get security fixes. The app and helper are versioned separately.

## Verifying a release

The [latest helper version](https://releases.togoapp.dev/latest) is listed on the release mirror. For a version such as `v1.1.6`, download the files from `https://releases.togoapp.dev/download/v1.1.6/<filename>`. The archive for macOS on Apple silicon is `togo_1.1.6_darwin_arm64.tar.gz`. The same directory contains `install.sh`, `BUILDINFO.json`, `SHA256SUMS` and `SHA256SUMS.minisig`. The signature’s trusted comment names the version so an older signed file cannot pass for a newer release.

The release public key is pinned in the helper source at [helper/internal/release/minisign.pub](helper/internal/release/minisign.pub). The install script and `togo update` carry the same key and refuse to install anything that does not verify.

To check a download by hand:

```sh
minisign -Vm SHA256SUMS -p /path/to/minisign.pub
sha256sum -c SHA256SUMS --ignore-missing     # on macOS: shasum -a 256 -c SHA256SUMS --ignore-missing
```

Check that the trusted comment minisign prints names the version you downloaded. On macOS the binary is also signed with a Developer ID certificate and notarized.
