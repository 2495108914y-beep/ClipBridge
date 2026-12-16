# Open-source export 1.8.3

This tree was prepared from the independent stable release candidate. It adds the approved first-party MIT license, third-party notices, and a documented build workflow. It does not change an existing released artifact. The repository no longer needs a precompiled Windows resource object. The Windows resource builder consumes the first-party ICO (SVG source also supplied), application manifest and canonical Go version to produce icons, manifest and VS_VERSION_INFO. The compiled object is excluded from the export.

The only in-tree upstream source is pinned Go vendor code; the Android recipe obtains a pinned ZXing JAR as well as build-only SDK and compiler tools. No tools, generated EXE/APK, opaque object, DLL, VPN/virtual audio driver, release profile, user data, signing key, active private service configuration or experimental in-app mesh is distributed. Existing public project links and update origin remain. See THIRD_PARTY_NOTICES.md for context.

Two independent local Windows cross-build outputs matched byte-for-byte and the PE version resource was inspected. The included native GitHub-hosted proof workflow is a draft, not a claim that Windows native verification or provider enrollment happened. The preexisting candidate's files are immutable; a final release with these changes needs a fresh rebuild and signing.
