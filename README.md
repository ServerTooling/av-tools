# AV tools

Small apps for running live sound and video.

- [Camera control](camera-control/README.md): a Linux app that steers up to 4 network PTZ cameras and
  sends the chosen one, with the mixer's sound, to YouTube, Zoom or OBS.
- [Voice simulator](voice-simulator/README.md): an Android app that stands in for singers and speakers
  while you learn and set up a mixer.

Download both from [Releases](../../releases). Each app updates itself from there.

Every merge to `main` tests and releases the apps it changed. Versions are year, month and build
number, such as 2027.01.12. Each app has its own build number, which goes up by one with every release
and doesn't start again each month.

Voice simulator releases need a signing key, made once with `voice-simulator/new-signing-key.sh`.
