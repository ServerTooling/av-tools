#!/bin/sh
# Run once, on your own computer. Makes the private key that signs Voice simulator releases, saves it
# in the repository's Actions secrets, and starts the first release.
# Needs: sudo apt install gh openjdk-21-jre-headless, then gh auth login
set -eu
repo=ServerTooling/av-tools
key="$HOME/voice-simulator-release.p12"
if [ -e "$key" ]; then
  echo "$key already exists. Phones only accept updates signed with the same key, so keep using it." >&2
  exit 1
fi
gh auth status
umask 077
password=$(od -An -N24 -tx1 /dev/urandom | tr -d ' \n')
KEY_PASSWORD=$password keytool -genkeypair -keystore "$key" -storetype PKCS12 -storepass:env KEY_PASSWORD \
  -alias release -keyalg RSA -keysize 4096 -validity 10000 -dname "CN=Voice Simulator"
printf '%s\n' "$password" > "$key.password"
base64 -w0 "$key" | gh secret set ANDROID_KEYSTORE_BASE64 --repo "$repo"
printf '%s' "$password" | gh secret set ANDROID_KEYSTORE_PASSWORD --repo "$repo"
gh workflow run voice-simulator.yml --repo "$repo" --ref main
echo "Done. Back up these two files somewhere private: $key and $key.password"
