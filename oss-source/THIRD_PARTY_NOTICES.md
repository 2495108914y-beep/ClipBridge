# Third-party notices and provenance

The root MIT license applies to ClipBridge's first-party code, documentation, SVG/drawable artwork, corresponding ICO resource input, and build scripts. It does not relicense upstream code. Preserve originating notices when redistributing source and binaries.

| Component | Source and pin | Notices |
|---|---|---|
| Windows QR generation | [skip2/go-qrcode, da1b6568686e](https://github.com/skip2/go-qrcode/tree/da1b6568686e); pseudo-version in windows/go.mod | MIT; keep Tom Harwood's copyright and permission text. |
| Windows Go system bindings | [golang.org/x/sys v0.42.0](https://github.com/golang/sys/tree/v0.42.0); vendored in Windows and data-root | BSD-3-Clause; keep license and PATENTS. |
| Windows Go runtime and standard library | [Go 1.26.12](https://go.dev/dl/) and its [vendored modules](https://github.com/golang/go/blob/go1.26.12/src/vendor/modules.txt) | Keep Go and modules' separate notices. Runtime copies for x/crypto, x/net, x/sys and x/text are included conservatively. |
| Android QR decoding | [ZXing core 3.5.3](https://github.com/zxing/zxing/tree/zxing-3.5.3), JAR SHA pinned in android/build.sh, transformed to DEX | Apache-2.0. Preserve the license and [upstream NOTICE](https://github.com/zxing/zxing/blob/zxing-3.5.3/NOTICE), SHA-256 4db4b60aace29ec6c5c4f13ca9cac1930d3c0c54bcc67dceead0c10771120e66. The whole upstream notice is kept conservatively even where named subcomponents are not separately shipped. |
| Android build tools only | Android SDK Platform/Build Tools 35 (including AAPT2/D8), ECJ 3.36.0, Java 21 | Obtain separately; none of these build tool executables or platform binaries is distributed here. |
| System and optional network prerequisites | Windows system APIs, Android framework, an existing VPN client or independently configured relay | No proprietary application dependency is distributed. No Flutter, VPN driver/software or experimental in-app mesh implementation is bundled. |

Distribute the full root MIT license, windows/THIRD_PARTY.txt and notices with the Windows portable download. Android assets contain the project license, ZXing Apache license and summaries plus upstream NOTICE. The local dataroot and update modules are first-party source; their vendor copies are not upstream dependencies.
