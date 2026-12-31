# AV tools

Small apps for running live sound and video.

Download both from [Releases](../../releases). Each app updates itself from there.

## Camera control

[Camera control](camera-control/README.md) is a Linux app that steers up to 4 network PTZ cameras and
sends the chosen one, with the mixer's sound, to YouTube, Zoom or OBS.

![Camera control, with the camera on air, three others below it, and controls to aim, zoom and recall saved shots](docs/screenshots/camera-control.png)

<details>
<summary>Adding a camera</summary>

![The settings window, with a camera's address, login and control type](docs/screenshots/camera-control-settings.png)

</details>

These show its built-in pretend cameras, which let you try it before you own one.

## Voice simulator

[Voice simulator](voice-simulator/README.md) is an Android app that stands in for singers and speakers
while you learn and set up a mixer.

<p>
  <img src="docs/screenshots/voice-simulator-speech.png" width="24%" alt="Speech: pick voices, a phrase, pitch and volume">
  <img src="docs/screenshots/voice-simulator-singing.png" width="24%" alt="Singing: two voices holding a note, with their pitches">
  <img src="docs/screenshots/voice-simulator-tone.png" width="24%" alt="Test tone: 1 kHz, with the nearest graphic EQ fader">
  <img src="docs/screenshots/voice-simulator-learn.png" width="24%" alt="Learn: a lesson on the parametric EQ">
</p>

## Releases

Every merge to `main` tests and releases the apps it changed. Versions are year, month and build
number, such as 2027.01.12. Each app has its own build number, which goes up by one with every release
and doesn't start again each month.

Voice simulator releases need a signing key, made once with `voice-simulator/new-signing-key.sh`.
