# ClipBridge / 剪桥

ClipBridge is a Windows and Android app for peer-to-peer clipboard sync, file transfer, and computer-audio playback. Pair trusted devices and select one per connection. You can use the local network, an existing private VPN, or a separately configured relay. ClipBridge does not install a VPN or virtual audio driver, set an exit, or bundle other VPN clients.

Official releases and the optional update check use the [ClipBridge GitHub project](https://github.com/2495108914y-beep/ClipBridge) and its [GitHub Pages update source](https://2495108914y-beep.github.io/ClipBridge). The update client verifies publisher-signed manifests and the downloaded artifact. An optional, explicitly configured mirror cannot change that signing trust.

## Build from source

Windows requires Go 1.26.12 and Python 3. From a clean tree on Windows, run `./tools/build-windows.ps1`. It generates the Windows resource from repository inputs, then verifies Windows product/version metadata without launching the app. Use `-IsolatedNativeTests` only in a fresh Windows test environment. The GitHub Actions workflow pins the Go archive and Actions revisions. It builds an unsigned verification artifact, never a production release. Optional `-PublicUpdatePem` accepts only the fingerprint of the existing release update public key. Without it, update checks are not configured.

Android requires Java 21, Bash, OpenSSL, curl, zip and unzip. `CLIPBRIDGE_UNSIGNED_ONLY=1 bash android/build.sh` builds an unsigned aligned APK using checksummed SDK tools, ECJ and ZXing; it won't read or create a signing key. A production update must use the existing Android signer. No production signing material belongs in source control or job logs.

## License and signing

First-party source and assets are [MIT](LICENSE), © 2026 Nya. Other components retain their own terms; see the [third-party notices](THIRD_PARTY_NOTICES.md). Our proposed [code signing and privacy policy](CODE_SIGNING_POLICY_DRAFT.md) does not imply that SignPath has enrolled or approved this project.
