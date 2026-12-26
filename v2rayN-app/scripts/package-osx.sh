#!/bin/bash
set -euo pipefail

Arch="$1"
OutputPath="$2"
Version="$3"
CustomSingBoxPath="${4:-}"
OutDmg="${5:-v2rayN-${Arch}.dmg}"

FileName="v2rayN-${Arch}.zip"
wget -nv -O "$FileName" "https://github.com/2dust/v2rayN-core-bin/raw/refs/heads/master/$FileName"
7z x -y "$FileName"
cp -rf "v2rayN-${Arch}"/* "$OutputPath"

if [ -n "$CustomSingBoxPath" ]; then
  mkdir -p "$OutputPath/bin/sing_box"
  cp -f "$CustomSingBoxPath" "$OutputPath/bin/sing_box/sing-box"
  chmod +x "$OutputPath/bin/sing_box/sing-box"
  echo "Bundled custom WhyNet sing-box into $OutputPath/bin/sing_box/sing-box"
fi

PackagePath="v2rayN-Package-${Arch}"
rm -rf "$PackagePath"
mkdir -p "$PackagePath/v2rayN.app/Contents/Resources"
cp -rf "$OutputPath" "$PackagePath/v2rayN.app/Contents/MacOS"
cp -f "$PackagePath/v2rayN.app/Contents/MacOS/v2rayN.icns" "$PackagePath/v2rayN.app/Contents/Resources/AppIcon.icns"
echo "When this file exists, app will not store configs under this folder" > "$PackagePath/v2rayN.app/Contents/MacOS/NotStoreConfigHere.txt"
chmod +x "$PackagePath/v2rayN.app/Contents/MacOS/v2rayN"

cat >"$PackagePath/v2rayN.app/Contents/Info.plist" <<-EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleLocalizations</key>
  <array>
    <string>zh-Hans</string>
    <string>zh-Hant</string>
    <string>en</string>
    <string>fa</string>
    <string>fr</string>
    <string>ru</string>
    <string>hu</string>
  </array>
  <key>CFBundleDisplayName</key>
  <string>v2rayN</string>
  <key>CFBundleExecutable</key>
  <string>v2rayN</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIconName</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>2dust.v2rayN</string>
  <key>CFBundleName</key>
  <string>v2rayN</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${Version}</string>
  <key>CSResourcesFileMapped</key>
  <true/>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSLocalNetworkUsageDescription</key>
  <string>v2rayN needs local network access to connect to devices and services on your network, such as a self-hosted subscription server, router, or NAS.</string>
  <key>LSMinimumSystemVersion</key>
  <string>13.6</string>
</dict>
</plist>
EOF

codesign --force --deep --sign - "$PackagePath/v2rayN.app" || true

rm -f "$OutDmg"
create-dmg \
    --volname "v2rayN WhyNet Installer" \
    --window-size 700 420 \
    --icon-size 100 \
    --icon "v2rayN.app" 160 185 \
    --hide-extension "v2rayN.app" \
    --app-drop-link 500 185 \
    "$OutDmg" \
    "$PackagePath/v2rayN.app"
