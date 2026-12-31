# Camera control

Runs on a Linux PC. Steers up to 4 network PTZ cameras from a web page, and sends the camera you
choose, with the mixer's sound, to YouTube, to Zoom on the same PC, or to OBS.

## Which cameras work

Each camera needs both of these. Look for them in the listing before buying:

- **RTSP video**, preferably H.264 at 1080p and 30 frames per second.
- **VISCA over IP** control.

NDI isn't used, so there's no need to pay extra for it. Security cameras that only offer ONVIF control
will show a picture, but this app can't move them.

## Install

On Ubuntu or Debian, download the newest `camera-control_*_amd64.deb` from [Releases](../../../releases), then:

    sudo apt install ~/Downloads/camera-control_*_amd64.deb

Open **Camera control** from your apps. It runs in the background and shows its page in your browser,
so closing the page doesn't stop a stream. To stop it, use **Settings > Quit Camera control**.

To try it with four pretend cameras, right-click its icon and choose **Try with pretend cameras**.

To start it whenever you log in: `systemctl --user enable --now camera-control`

**Updates.** The app checks GitHub when it starts and once a day, and shows an **Update** button. Your
computer asks for your password, then the app restarts on the new version. It won't update while YouTube
or Zoom is on.

To build the installer yourself, with Go 1.24 or newer: `packaging/build-deb.sh`

## Add cameras

The PC must be on the same network (VLAN) as the cameras. The page looks for new cameras by itself,
and **Settings > Find cameras** looks again. Type the camera's username and password, and the app
finds its video address and control type.

Reserve each camera's IP address in the router, so that it doesn't change later.

## Sound

Connect the mixer by USB, then choose it in **Settings > Sound**. A mixer shows many channels: pick
the two that carry the main mix, and watch the meter at the top of the page. Which channels those are
depends on the mixer's own USB routing.

Camera pictures arrive a little late, so the sound has to wait for them. To set the delay by ear, choose
**Check sound** at the top of the page. It records someone clapping in front of the camera, then replays
it while you move the delay until the clap matches the hands. YouTube and Zoom both use that delay.
Listen on headphones or the computer's own speakers, not through the mixer.

## Set up YouTube

Copy the stream key from YouTube Studio (Create > Go live > Stream) into **Settings > YouTube**, then
press **Start YouTube** and confirm. It uses about 6 Mbps of upload. If the connection drops, the app
keeps trying. It never starts streaming by itself, even after a restart.

## Set up Zoom

Once per computer, add a virtual webcam to Linux:

    sudo apt install v4l2loopback-dkms
    echo 'options v4l2loopback video_nr=10 card_label="PTZ Camera" exclusive_caps=1' | sudo tee /etc/modprobe.d/v4l2loopback.conf
    echo v4l2loopback | sudo tee /etc/modules-load.d/v4l2loopback.conf
    sudo modprobe v4l2loopback

With Secure Boot on, Ubuntu asks you to set a password and confirm it at the next restart.

Press **Start Zoom camera**, then open Zoom and choose **PTZ Camera** as the camera and
**PTZ_Microphone** as the microphone. In Zoom's audio settings, turn on **Original sound for
musicians**, or Zoom will filter out the music.

## Use OBS as well

Under **Settings > More outputs**, enter `udp://127.0.0.1:5000`, or the other computer's IP address.
The same screen says what to enter in OBS.

## Controls

- Drag the pad or use the arrow keys to aim. Hold + or - to zoom. Keys 1 to 4 choose a camera.
- Choosing a camera only controls it. **Put on air** is what viewers see change.
- **Save this shot** stores where the camera points under a name you choose, up to 6 per camera.
- If the browser closes while a camera is moving, the camera stops within about a second.
- If the camera on air drops out, viewers keep seeing its last picture until you switch.

## Use it from a tablet

There is no login, so by default the page only opens on the PC itself. To allow other devices on the
same network, run
`camera-control -listen 0.0.0.0:8090`. Only do that on a network guests can't reach.

Settings, including camera passwords and the stream key, are in `~/.config/camera-control/config.json`,
readable only by you.

## Tests

`go test ./...` runs the whole app against simulated cameras and a stand-in for YouTube. It needs ffmpeg.
