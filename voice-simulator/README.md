# Voice Simulator

An Android app that stands in for singers and speakers while you learn and set up a mixer such as the
Allen & Heath QU-16. Hold a mic at the phone's speaker and the app plays:

- **Speech**: a phrase as a deep man, man, woman, high woman or child, made from the phone's own
  text-to-speech voices.
- **Singing**: a synthetic voice at an exact pitch, holding a note or singing a scale.
- **Test tone**: one frequency, a sweep or pink noise, with the nearest graphic EQ fader.
- **Learn**: short lessons on gain, gate, PEQ and compressor. Hear each effect on the phone, then
  make the same change on the mixer.

Several voices can play together. Every voice plays at the same loudness, so the volume setting
means the same thing for all of them. **Run all voices** goes through each voice at three volumes.

## Good to know

- Phone speakers are weak on low notes, so a deep man sounds thinner than in real life. For low-end
  tests, play the app through a bigger speaker.
- If you connect the phone to the mixer by cable, use a line input and leave 48V phantom power off.
- Speech needs an offline English voice. Most phones have one; otherwise install Speech Services by
  Google.

## Install

On an Android 8 or newer phone, download the newest `voice-simulator.apk` from
[Releases](../../../releases), open it and allow installs from that source.

The app checks GitHub once a day and shows an **Update** button when there is a newer version. Android
asks you to confirm the first time.

## Code

- `engine/`: all sound, as plain Kotlin without Android. Test with `./gradlew :engine:test`.
- `app/`: the screen, playback and text-to-speech. `./gradlew :app:assembleRelease` needs the
  Android SDK.
