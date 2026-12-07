#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
sdk="${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK directory}"
tools="$sdk/build-tools/35.0.0"
platform="$sdk/platforms/android-35/android.jar"
java="${JAVA_HOME:?Set JAVA_HOME to a JDK 21 directory}/bin"
out="$PWD/build"
mkdir -p "$out/classes" "$out/dex"
"$tools/aapt2" compile --dir res -o "$out/res.zip"
"$tools/aapt2" link --debug-mode --manifest AndroidManifest.xml -I "$platform" -o "$out/unsigned.apk" "$out/res.zip"
"$java/javac" --release 11 -classpath "$platform" -d "$out/classes" src/io/paymux/thai/*.java
"$java/jar" cf "$out/bridge.jar" -C "$out/classes" .
"$tools/d8" --lib "$platform" --min-api 26 --output "$out/dex" "$out/bridge.jar"
(cd "$out/dex" && zip -q -j "$out/unsigned.apk" classes.dex)
"$tools/zipalign" -f 4 "$out/unsigned.apk" "$out/aligned.apk"
if [ ! -f "$out/debug.keystore" ]; then
    "$java/keytool" -genkeypair -keystore "$out/debug.keystore" -storepass android -keypass android \
        -alias paymux-debug -dname "CN=Paymux Local Development" -keyalg RSA -keysize 2048 -validity 3650
fi
"$tools/apksigner" sign --ks "$out/debug.keystore" --ks-pass pass:android --out "$out/paymux-thai-bridge.apk" "$out/aligned.apk"
"$tools/apksigner" verify "$out/paymux-thai-bridge.apk"
printf '%s\n' "$out/paymux-thai-bridge.apk"
