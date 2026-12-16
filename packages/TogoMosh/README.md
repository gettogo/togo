TogoMosh links the Mosh client, which is free software under the GNU General Public License version 3 (see LICENSE).
Mosh grants additional permission for distribution through app stores: see [COPYING.iOS](https://github.com/blinksh/mosh/blob/3640d36678dc415ba24f03d7f6fb20a0dac1fa6b/COPYING.iOS).

## Building with Xcode 27.3

Run `make ios-gen` from the repository root. It prepares Blink's protobuf framework before SwiftPM resolves the package. For a standalone package build or cached XcodeGen run, first run `/usr/bin/python3 scripts/prepare_protobuf.py` from the repository root.

The upstream 3.21.1 archive has four dangling links in the macOS and Mac Catalyst slices. Xcode 27.3 rejects the archive even when building for iOS. The script verifies the archive checksum, removes only those links and checks the resulting files before publishing them under `Artifacts/`. Both iOS slices stay byte-identical to the original inputs. Later runs verify and reuse the local copy offline.

Run `/usr/bin/python3 -B scripts/test_prepare_protobuf.py` for the offline checks.
