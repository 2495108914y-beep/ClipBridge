#!/usr/bin/env bash
# Linux, JRE 21 / keytool, curl, unzip, zip. No Android Studio required.
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p .build
chmod 700 .build
B="$PWD/.build"
fetch(){
  if [ ! -f "$B/$1" ]; then
    curl --fail --location --retry 2 --max-time 240 "$2" -o "$B/$1.partial"
    mv "$B/$1.partial" "$B/$1"
  fi
  echo "$3  $B/$1" | sha256sum --check
}
fetch build.zip https://dl.google.com/android/repository/build-tools_r35_linux.zip bd3a4966912eb8b30ed0d00b0cda6b6543b949d5ffe00bea54c04c81e1561d88
fetch platform.zip https://dl.google.com/android/repository/platform-35_r02.zip 0988cacad01b38a18a47bac14a0695f246bc76c1b06c0eeb8eb0dc825ab0c8e0
fetch ecj.jar https://repo.maven.apache.org/maven2/org/eclipse/jdt/ecj/3.36.0/ecj-3.36.0.jar a9a969911a55ffd7ad04d3ca4caf4f363b7b80a27701289dba3cc713084080c0
fetch core.jar https://repo.maven.apache.org/maven2/com/google/zxing/core/3.5.3/core-3.5.3.jar 8d8064c1636fdaef7189dd9055c7d59950a8940a12f2293956446ec3c109fd82
T="$B/android-15"
API="$B/android-35/android.jar"
[ -x "$T/aapt2" ] || unzip -oq "$B/build.zip" -d "$B"
[ -f "$API" ] || unzip -oq "$B/platform.zip" -d "$B"
O=$(mktemp -d "$B/stage.XXXXXXXX")
mkdir -p "$O/gen" "$O/classes" "$O/assets"
# Update trust is compiled in. No config implies no request at all.
for reserved in clipbridge-update-origin.txt clipbridge-update-public.pem LICENSE-ClipBridge.txt; do
  [ ! -e "assets/$reserved" ] || { echo "Reserved update asset: $reserved" >&2; exit 1; }
done
echo '4db4b60aace29ec6c5c4f13ca9cac1930d3c0c54bcc67dceead0c10771120e66  assets/NOTICE-ZXing.txt' | sha256sum --check
cp -a assets/. "$O/assets/"
cp ../LICENSE "$O/assets/LICENSE-ClipBridge.txt"
origin=${CLIPBRIDGE_UPDATE_ORIGIN:-}
pub=${CLIPBRIDGE_UPDATE_PUBLIC_PEM:-}
if [ -n "$origin" ] || [ -n "$pub" ]; then
  [ -n "$origin" ] && [ -n "$pub" ] && [ -r "$pub" ] || {
    echo "Update build requires both CLIPBRIDGE_UPDATE_ORIGIN and CLIPBRIDGE_UPDATE_PUBLIC_PEM." >&2; exit 1;
  }
  [[ "$origin" =~ ^https://[A-Za-z0-9][A-Za-z0-9./:_-]{2,383}$ ]] || {
    echo "Update source must be an HTTPS origin with an optional fixed path." >&2; exit 1;
  }
  # Export only the actual public SPKI. Never archive the supplied file itself.
  openssl pkey -pubin -in "$pub" -pubout -out "$O/assets/clipbridge-update-public.pem"
  openssl pkey -pubin -in "$O/assets/clipbridge-update-public.pem" -text_pub -noout | grep -q 'ASN1 OID: prime256v1' || {
    echo "Update public key must be ECDSA P-256." >&2; exit 1;
  }
  printf '%s\n' "$origin" > "$O/assets/clipbridge-update-origin.txt"
fi
"$T/aapt2" compile --dir res -o "$O/res.zip"
"$T/aapt2" link -o "$O/unsigned.apk" -I "$API" --java "$O/gen" --manifest AndroidManifest.xml -A "$O/assets" "$O/res.zip"
java -jar "$B/ecj.jar" -1.8 -encoding UTF-8 -proc:none -nowarn -bootclasspath "$API:$T/core-lambda-stubs.jar" -cp "$B/core.jar" -d "$O/classes" src/app/clipbridge/*.java ../update/java/app/clipbridge/update/ClipBridgeUpdate.java \
    ../android-update/src/app/clipbridge/update/*.java "$O/gen/app/clipbridge/R.java"
(cd "$O/classes"; zip -q -r "$O/app.jar" .)
"$T/d8" --release --min-api 26 --lib "$API" --output "$O" "$O/app.jar" "$B/core.jar"
(cd "$O"; zip -q unsigned.apk classes.dex)
"$T/zipalign" -f 4 "$O/unsigned.apk" "$O/aligned.apk"
if [ "${CLIPBRIDGE_UNSIGNED_ONLY:-0}" = 1 ]; then
  apk="${CLIPBRIDGE_ANDROID_OUTPUT:-ClipBridge-Android-unsigned.apk}"
  cp "$O/aligned.apk" "$apk"
  "$T/zipalign" -c 4 "$apk"
  sha256sum "$apk"
  exit 0
fi
if [ ! -f "$B/release.p12" ]; then
  (umask 077
   head -c 48 /dev/urandom | base64 > "$B/store.pass"
   keytool -genkeypair -noprompt -keystore "$B/release.p12" -storetype PKCS12 -storepass:file "$B/store.pass" \
     -alias clipbridge -keyalg RSA -keysize 3072 -validity 10950 -dname "CN=ClipBridge Personal Build,OU=Android")
fi
apk="${CLIPBRIDGE_ANDROID_OUTPUT:-ClipBridge-Android.apk}"
"$T/apksigner" sign --ks "$B/release.p12" --ks-pass "file:$B/store.pass" --ks-key-alias clipbridge \
    --v1-signing-enabled false --v2-signing-enabled true --v3-signing-enabled true --v4-signing-enabled false \
    --out "$apk" "$O/aligned.apk"
"$T/apksigner" verify --verbose --print-certs "$apk"
"$T/zipalign" -c 4 "$apk"
"$T/aapt" dump badging "$apk" | grep -E '^(package:|sdkVersion|targetSdkVersion|application-label:|launchable-activity|uses-permission:|uses-feature:)'
sha256sum "$apk"
wc -c "$apk"
