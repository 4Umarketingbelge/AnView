#!/bin/sh
# Сборка APK: нужны aapt, dalvik-exchange (dx), zipalign, apksigner, JDK
set -e; cd "$(dirname "$0")"; J=/usr/lib/android-sdk/platforms/android-23/android.jar; O=/tmp/anapk
rm -rf $O; mkdir -p $O/cls $O/assets; cp ../web/dist.html $O/assets/index.html
javac -nowarn -source 8 -target 8 -bootclasspath $J -d $O/cls src/app/anview/Main.java 2>&1 | grep -E "error|\.java" || true
dalvik-exchange --dex --min-sdk-version=24 --output=$O/classes.dex $O/cls
aapt package -f -M AndroidManifest.xml -S res -A $O/assets -I $J -F $O/u.apk
(cd $O && aapt add u.apk classes.dex >/dev/null)
zipalign -f 4 $O/u.apk $O/a.apk
[ -f anview.p12 ] || keytool -genkeypair -keystore anview.p12 -storetype PKCS12 -storepass anview-local -alias anview -keyalg RSA -keysize 3072 -validity 12000 -dname "CN=AnView" 2>/dev/null
apksigner sign --ks anview.p12 --ks-pass pass:anview-local --ks-key-alias anview --min-sdk-version 24 --out ../web/anview.apk $O/a.apk
apksigner verify -v ../web/anview.apk 2>/dev/null | head -5
