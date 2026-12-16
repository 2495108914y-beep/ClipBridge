# Proposed code signing and privacy policy

This is a proposal to use SignPath Foundation for Windows Authenticode if accepted. Nothing in this policy states that an unsigned build, application or local validation was signed or approved by SignPath. Keep production signing keys, service credentials and signing requests out of the source and build logs.

## Signing

- Publish and review the exact commit plus build scripts. Produce the Windows binary in registered CI from pinned inputs, inspect the resulting metadata, and have a designated maintainer review the signing request. Identify actual committer, reviewer and approver roles before applying, and use MFA on all involved accounts. Publish the final policy on the homepage and downloads page.
- Authenticode is different from the CBU1 update signature and the Android APK signer. An EXE must have its final Authenticode state before signing an update manifest for its bytes. Do not replace bytes under a build number whose release is already published.
- See [SignPath Foundation terms](https://signpath.org/terms) and [source origin verification](https://docs.signpath.io/origin-verification/). Publish any required provider attribution only after enrollment.

## Privacy

- Clipboard and file sharing is limited to the current paired connection and enabled features. Audio is sent to the paired device that requests a stream under the configured authorization. File auto-accept and local clipboard recording are configurable: local history is optional and stores permitted text on the user's device; deleting or keeping local history is a separate choice.
- By default, manual update checks connect to the official project update origin; the selected optional mirror can see ordinary access metadata such as the source IP. It cannot authorize a replacement update. When the user chooses an external VPN or relay, those operators can observe traffic metadata. The connection still protects paired clipboard and file data with transport encryption.
- To stop Windows startup, turn off login startup in Settings; then exit the tray app and remove the portable program if you no longer need it. Keep the independent data folder unless you explicitly want to remove its settings and history. Android startup can be turned off in Settings; Android uninstall removes app-private data under the system's normal rules. Saved copies in a selected file directory are independent. Uninstall and removal instructions are not a request to delete anyone's data.
