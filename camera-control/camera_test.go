package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatal("never happened: " + what)
}

func TestCommandBytes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		got  []byte
		want string
	}{
		{"up and right at full speed", driveCmd(1, 1), "\x81\x01\x06\x01\x18\x14\x02\x01\xff"},
		{"slow left", driveCmd(-0.01, 0), "\x81\x01\x06\x01\x01\x01\x01\x03\xff"},
		{"stop", driveCmd(0, 0), "\x81\x01\x06\x01\x01\x01\x03\x03\xff"},
		{"zoom in", zoomCmd(1), "\x81\x01\x04\x07\x27\xff"},
		{"zoom out slowly", zoomCmd(-0.05), "\x81\x01\x04\x07\x30\xff"},
		{"zoom stop", zoomCmd(0), "\x81\x01\x04\x07\x00\xff"},
		{"full zoom", zoomToCmd(1), "\x81\x01\x04\x47\x04\x00\x00\x00\xff"},
		{"save shot 3", presetCmd(3, true), "\x81\x01\x04\x3f\x01\x03\xff"},
	} {
		if string(c.got) != c.want {
			t.Errorf("%s: got % x", c.name, c.got)
		}
	}
}

func TestSonyHeader(t *testing.T) {
	t.Parallel()
	conn, _ := net.ListenPacket("udp", "127.0.0.1:0")
	defer conn.Close()
	packets := make(chan []byte, 10)
	go func() {
		for {
			buf := make([]byte, 64)
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			packets <- buf[:n]
			reply := []byte{1, 0x11, 0, 3, buf[4], buf[5], buf[6], buf[7], 0x90, 0x41, 0xFF}
			conn.WriteTo(reply, from)
		}
	}()
	l := newLink("127.0.0.1", "visca-sony", conn.LocalAddr().(*net.UDPAddr).Port)
	defer l.close()
	for range 2 {
		if _, err := l.send(homeCmd, false); err != nil {
			t.Fatal(err)
		}
	}
	if reset := <-packets; !bytes.Equal(reset, []byte{2, 0, 0, 1, 0, 0, 0, 0, 1}) {
		t.Errorf("first packet should reset the sequence, got % x", reset)
	}
	for want := uint32(1); want <= 2; want++ {
		p := <-packets
		if !bytes.Equal(p[:4], []byte{1, 0, 0, 5}) || binary.BigEndian.Uint32(p[4:]) != want || !bytes.Equal(p[8:], homeCmd) {
			t.Errorf("packet %d: % x", want, p)
		}
	}
}

func TestTCPReconnectsAndSplitReplies(t *testing.T) {
	t.Parallel()
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 64)
			conn.Read(buf)
			conn.Write([]byte{0x90})
			time.Sleep(20 * time.Millisecond)
			conn.Write([]byte{0x41, 0xFF})
			conn.Close() // like a camera that restarted
		}
	}()
	l := newLink("127.0.0.1", "visca-tcp", listener.Addr().(*net.TCPAddr).Port)
	defer l.close()
	for i := range 3 {
		if _, err := l.send(homeCmd, false); err != nil {
			t.Fatalf("command %d: %v", i, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// rig is the whole app, with two simulated cameras in place of real ones.
type rig struct {
	t    *testing.T
	app  *app
	web  *httptest.Server
	sims []*simCamera
}

func newRig(t *testing.T, obs string) *rig {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	r := &rig{t: t}
	c := defaultConfig()
	c.Outputs.OBS = obs
	for i, name := range []string{"Wide", "Podium"} {
		sim, err := startSimCamera(i, 0, freePort(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sim.close)
		r.sims = append(r.sims, sim)
		cc := sim.config(name)
		c.Cameras[i] = &cc
	}
	r.app = newApp(c, size{640, 360, 30}, filepath.Join(t.TempDir(), "sub", "config.json"))
	t.Cleanup(r.app.close)
	r.web = httptest.NewServer(r.app.handler())
	t.Cleanup(r.web.Close)
	return r
}

func freePort(t *testing.T) int {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).Port
}

func (r *rig) call(method, path, body string, wantCode int) map[string]any {
	r.t.Helper()
	req, _ := http.NewRequest(method, r.web.URL+"/api/"+path, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantCode {
		r.t.Fatalf("%s %s: got %d %s", method, path, resp.StatusCode, data)
	}
	var out map[string]any
	json.Unmarshal(data, &out)
	return out
}

func TestSteering(t *testing.T) {
	t.Parallel()
	r := newRig(t, "")
	first, second := r.sims[0], r.sims[1]

	r.call("POST", "cameras/2/move", `{"pan":1,"tilt":0.5,"zoom":0}`, 200)
	eventually(t, "camera 2 turns right and up", func() bool { p := second.position(); return p.x > 0.55 && p.y < 0.49 })
	if first.position() != (position{0.5, 0.5, 0}) {
		t.Error("camera 1 moved too")
	}
	r.call("POST", "cameras/2/move", `{}`, 200)
	if second.motion() != (motion{}) {
		t.Error("camera 2 kept moving after stop")
	}

	r.call("POST", "cameras/1/zoom", `{"level":0.5}`, 200)
	if level := r.call("GET", "cameras/1/zoom", "", 200)["level"].(float64); level != 0.5 {
		t.Errorf("zoom level %v", level)
	}
	r.call("PUT", "cameras/1/shots/1", `{"name":" Speaker ","position":true}`, 200)
	r.call("POST", "cameras/1/home", "", 200)
	if first.position().zoom != 0 {
		t.Error("home should zoom out on the simulator")
	}
	r.call("PUT", "cameras/1/shots/1", `{"name":"Podium"}`, 200) // renaming mustn't save the new position
	r.call("POST", "cameras/1/shots/1/recall", "", 200)
	if first.position().zoom != 0.5 {
		t.Error("saved shot wasn't restored")
	}

	saved, err := loadConfig(r.app.path)
	if err != nil || saved.Cameras[0].Shots[0] != "Podium" || saved.Cameras[1].Shots[0] != "" {
		t.Errorf("saved shots: %+v, %v", saved.Cameras[0], err)
	}
	edited, _ := json.Marshal(first.config("Front"))
	r.call("PUT", "cameras/1", string(edited), 200)
	if name := r.app.config.Cameras[0].Shots[0]; name != "Podium" {
		t.Errorf("editing the camera lost its shots: %q", name)
	}
	r.call("PUT", "cameras/1/shots/1", `{"name":""}`, 200)
	if name := r.app.config.Cameras[0].Shots[0]; name != "" {
		t.Errorf("deleted shot is still there: %q", name)
	}
	r.call("PUT", "cameras/1/shots/2", `{"name":"","position":true}`, 400)
	r.call("PUT", "cameras/1/shots/7", `{"name":"x","position":true}`, 400)

	r.call("POST", "cameras/1/move", `{"pan":7}`, 400)
	r.call("POST", "cameras/3/home", "", 400)
	r.call("POST", "cameras/9/home", "", 400)

	first.setSilent(true)
	if msg := r.call("POST", "cameras/1/home", "", 502)["error"].(string); !strings.Contains(msg, "didn't confirm") {
		t.Error(msg)
	}
}

func TestStopsWhenBrowserDisappears(t *testing.T) {
	t.Parallel()
	r := newRig(t, "")
	sim := r.sims[0]
	for range 4 { // a held button repeats, which keeps the camera moving
		r.call("POST", "cameras/1/move", `{"pan":0.2,"zoom":0.2}`, 200)
		time.Sleep(400 * time.Millisecond)
	}
	if sim.motion().Pan == 0 {
		t.Fatal("stopped while the button was still held")
	}
	eventually(t, "safety stop", func() bool { return sim.motion() == motion{} })
}

// TestSwitchingReachesOBS records what OBS would receive and checks the picture changes
// from one camera to the other without the stream breaking.
func TestSwitchingReachesOBS(t *testing.T) {
	t.Parallel()
	port := itoa(freePort(t))
	r := newRig(t, "udp://127.0.0.1:"+port)
	online := func(i int) bool {
		c := r.call("GET", "status", "", 200)["cameras"].([]any)[i].(map[string]any)
		return c["online"].(bool)
	}
	eventually(t, "both cameras have a picture", func() bool { return online(0) && online(1) })
	eventually(t, "preview", func() bool { return bytes.HasPrefix(r.app.cameras[1].capture.preview(), []byte{0xFF, 0xD8}) })

	const w, h = 32, 18
	obs := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-analyzeduration", "1000000",
		"-i", "udp://0.0.0.0:"+port, "-vf", "scale=32:18", "-pix_fmt", "yuv420p", "-f", "rawvideo", "pipe:1")
	out, _ := obs.StdoutPipe()
	if err := obs.Start(); err != nil {
		t.Fatal(err)
	}
	defer obs.Wait()
	defer obs.Process.Kill()

	corner := make(chan yuv) // color of the wall in the top left of each frame OBS gets
	go func() {
		defer close(corner)
		frame := make([]byte, w*h*3/2)
		for {
			if _, err := io.ReadFull(out, frame); err != nil {
				return
			}
			corner <- yuv{frame[w+1], frame[w*h], frame[w*h*5/4]}
		}
	}()
	waitFor := func(want yuv) {
		t.Helper()
		var last yuv
		timeout := time.After(20 * time.Second)
		for {
			select {
			case last = <-corner:
				if near(last, want) {
					return
				}
			case <-timeout:
				t.Fatalf("OBS never got color %v, last was %v", want, last)
			}
		}
	}
	waitFor(simWalls[0])
	r.call("POST", "cameras/2/live", "", 200)
	waitFor(simWalls[1])
	r.call("POST", "cameras/1/live", "", 200)
	waitFor(simWalls[0])

	// The live camera fails: OBS must keep getting frames, and a dead camera can't be put live.
	r.sims[1].encoder.Process.Kill()
	eventually(t, "camera 2 shown as offline", func() bool { return !online(1) })
	r.call("POST", "cameras/2/live", "", 400)
	r.sims[0].encoder.Process.Kill()
	eventually(t, "camera 1 shown as offline", func() bool { return !online(0) })
	for range 60 {
		select {
		case c, ok := <-corner:
			if !ok || !near(c, simWalls[0]) {
				t.Fatalf("OBS lost the last picture: %v %v", c, ok)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("OBS stopped getting frames")
		}
	}
}

func near(a, b yuv) bool {
	for i := range a {
		if d := int(a[i]) - int(b[i]); d < -4 || d > 4 {
			return false
		}
	}
	return true
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestSettings(t *testing.T) {
	t.Parallel()
	r := newRig(t, "")
	put := func(url, username, password string, code int) {
		t.Helper()
		body, _ := json.Marshal(cameraConfig{Name: "Balcony", Host: "127.0.0.1", Protocol: "visca-tcp", Port: 9,
			URL: url, Username: username, Password: password})
		r.call("PUT", "cameras/3", string(body), code)
	}
	put("file:///etc/passwd", "", "", 400)
	put("rtsp://127.0.0.1:9/1", "admin", "s@cret/1", 200)
	if shown, _ := json.Marshal(r.call("GET", "status", "", 200)); bytes.Contains(shown, []byte("cret")) {
		t.Errorf("password reached the browser: %s", shown)
	}
	put("rtsp://127.0.0.1:9/2", "admin", "", 200) // edited, password left blank
	saved, err := loadConfig(r.app.path)
	if err != nil || saved.Cameras[2].videoURL() != "rtsp://admin:s%40cret%2F1@127.0.0.1:9/2" {
		t.Errorf("saved %+v, %v", saved.Cameras[2], err)
	}
	put("rtsp://bob:pasted@127.0.0.1:9/2", "", "", 200)
	if saved, _ := loadConfig(r.app.path); saved.Cameras[2].URL != "rtsp://127.0.0.1:9/2" || saved.Cameras[2].Password != "pasted" {
		t.Errorf("pasted login: %+v", saved.Cameras[2])
	}
	if info, _ := os.Stat(r.app.path); info.Mode().Perm() != 0o600 {
		t.Errorf("settings file is %v", info.Mode())
	}

	r.call("DELETE", "cameras/3", "", 200)
	if saved, _ := loadConfig(r.app.path); saved.Cameras[2] != nil {
		t.Error("camera wasn't removed")
	}
	const sound = `"sound":{"source":"mixer","channels":32,"left":%s,"right":18,"delay":200}`
	outputs := func(youtube, key, zoom, obs, left string, code int) {
		t.Helper()
		r.call("PUT", "outputs", `{"youtubeUrl":"`+youtube+`","youtubeKey":"`+key+`","zoomDevice":"`+zoom+`","obs":"`+obs+`",`+
			strings.Replace(sound, "%s", left, 1)+`}`, code)
	}
	r.call("POST", "youtube/start", "", 400) // no key yet
	const yt = "rtmp://127.0.0.1:1/live2"
	outputs(yt, "abcd-1234", "/dev/video10", "", "17", 200)
	outputs(yt, "", "/dev/video10", "udp://127.0.0.1:"+itoa(freePort(t)), "1", 200)
	outputs("file:///tmp/x", "", "/dev/video10", "", "1", 400)
	outputs(yt, "a b", "/dev/video10", "", "1", 400)
	outputs(yt, "", "/dev/sda", "", "1", 400)
	outputs(yt, "", "/dev/video10", "/tmp/file", "1", 400)
	outputs(yt, "", "/dev/video10", "", "33", 400)
	if saved, _ := loadConfig(r.app.path); saved.Outputs.YouTubeKey != "abcd-1234" || saved.Outputs.Sound.Left != 1 {
		t.Errorf("saved outputs: %+v", saved.Outputs)
	}

	// Nothing answers at that address. The reason must be shown, without the key.
	r.call("POST", "youtube/start", "", 200)
	eventually(t, "YouTube error", func() bool { return r.app.youtube.error() != "" })
	if shown, _ := json.Marshal(r.call("GET", "status", "", 200)); bytes.Contains(shown, []byte("abcd-1234")) {
		t.Errorf("stream key reached the browser: %s", shown)
	}
	outputs(yt, "other", "/dev/video10", "", "1", 400) // not while it is running
	r.call("POST", "youtube/stop", "", 200)
}

func TestOtherSitesAreRefused(t *testing.T) {
	t.Parallel()
	h := (&app{}).handler()
	for _, c := range []struct {
		host, origin string
		want         int
	}{
		{"127.0.0.1:8090", "", 200},
		{"192.168.1.5:8090", "http://192.168.1.5:8090", 200},
		{"127.0.0.1:8090", "https://evil.example", 403},
		{"evil.example:8090", "", 403},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = c.host
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("%v: got %d", c, w.Code)
		}
	}
}

// fakeONVIF is a camera whose clock is years off and which reports an old IP address.
func fakeONVIF(t *testing.T, username, password string) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		reply := func(body string) {
			io.WriteString(w, `<?xml version="1.0"?><SOAP:Envelope xmlns:SOAP="http://www.w3.org/2003/05/soap-envelope" xmlns:t="t"><SOAP:Body>`+body+`</SOAP:Body></SOAP:Envelope>`)
		}
		if bytes.Contains(data, []byte("GetSystemDateAndTime")) {
			reply(`<t:GetSystemDateAndTimeResponse><t:SystemDateAndTime><t:UTCDateTime><t:Time><t:Hour>1</t:Hour><t:Minute>2</t:Minute><t:Second>3</t:Second></t:Time><t:Date><t:Year>2000</t:Year><t:Month>1</t:Month><t:Day>1</t:Day></t:Date></t:UTCDateTime></t:SystemDateAndTime></t:GetSystemDateAndTimeResponse>`)
			return
		}
		var login struct {
			Username string `xml:"Header>Security>UsernameToken>Username"`
			Password string `xml:"Header>Security>UsernameToken>Password"`
			Nonce    string `xml:"Header>Security>UsernameToken>Nonce"`
			Created  string `xml:"Header>Security>UsernameToken>Created"`
		}
		decodeXML(data, &login)
		nonce, _ := base64.StdEncoding.DecodeString(login.Nonce)
		want := sha1.Sum([]byte(string(nonce) + login.Created + password))
		if login.Username != username || login.Password != base64.StdEncoding.EncodeToString(want[:]) ||
			!strings.HasPrefix(login.Created, "2000-01-01T01:02:") {
			w.WriteHeader(400)
			reply(`<SOAP:Fault><SOAP:Code><SOAP:Subcode><SOAP:Value>ter:NotAuthorized</SOAP:Value></SOAP:Subcode></SOAP:Code></SOAP:Fault>`)
			return
		}
		switch {
		case bytes.Contains(data, []byte("GetCapabilities")):
			_, port, _ := net.SplitHostPort(r.Host)
			reply(`<t:GetCapabilitiesResponse><t:Capabilities><t:Media><t:XAddr>http://10.9.9.9:` + port + `/onvif/media</t:XAddr></t:Media></t:Capabilities></t:GetCapabilitiesResponse>`)
		case bytes.Contains(data, []byte("GetProfiles")):
			profile := func(token, encoding, width string) string {
				return `<t:Profiles token="` + token + `"><t:VideoEncoderConfiguration><t:Encoding>` + encoding + `</t:Encoding><t:Resolution><t:Width>` + width + `</t:Width></t:Resolution></t:VideoEncoderConfiguration></t:Profiles>`
			}
			reply(`<t:GetProfilesResponse>` + profile("4k", "H264", "3840") + profile("hd", "H264", "1920") + profile("sd", "H264", "640") + profile("other", "H265", "1920") + `</t:GetProfilesResponse>`)
		case bytes.Contains(data, []byte("<ProfileToken>hd</ProfileToken>")):
			reply(`<t:GetStreamUriResponse><t:MediaUri><t:Uri>rtsp://10.9.9.9:554/stream?a=1&amp;b=2</t:Uri></t:MediaUri></t:GetStreamUriResponse>`)
		default:
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestSignInFindsVideo(t *testing.T) {
	t.Parallel()
	camera := fakeONVIF(t, "admin", "p<ss&")
	got, err := videoAddress(t.Context(), camera.URL+"/onvif/device_service", "admin", "p<ss&")
	if err != nil || got != "rtsp://127.0.0.1:554/stream?a=1&b=2" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := videoAddress(t.Context(), camera.URL, "admin", "wrong"); err != errLogin {
		t.Errorf("wrong password: %v", err)
	}
}

func TestDiscovery(t *testing.T) {
	t.Parallel()
	conn, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	defer conn.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			if bytes.Contains(buf[:n], []byte("NetworkVideoTransmitter")) {
				conn.WriteTo([]byte("not xml"), from)
				conn.WriteTo([]byte(`<?xml version="1.0"?><e:Envelope xmlns:e="e" xmlns:d="d"><e:Body><d:ProbeMatches><d:ProbeMatch><d:Scopes>onvif://www.onvif.org/type/ptz onvif://www.onvif.org/name/Tenveo%20NV10</d:Scopes><d:XAddrs>https://10.9.9.9/onvif http://10.9.9.9:2000/onvif/device_service</d:XAddrs></d:ProbeMatch></d:ProbeMatches></e:Body></e:Envelope>`), from)
			}
		}
	}()
	found := probe(t.Context(), "127.0.0.1:0", conn.LocalAddr().String())
	want := foundCamera{"Tenveo NV10", "127.0.0.1", "http://127.0.0.1:2000/onvif/device_service"}
	if len(found) == 0 || found[0] != want {
		t.Errorf("found %+v", found)
	}
	a := &app{}
	if left := a.newCameras([]foundCamera{want}); len(left) != 1 {
		t.Error("new camera left out")
	}
	a.config.Cameras[1] = &cameraConfig{Host: want.Host}
	if left := a.newCameras([]foundCamera{want}); len(left) != 0 {
		t.Error("camera already set up was offered again")
	}
}

func TestSoundSources(t *testing.T) {
	t.Parallel()
	list, err := parseSources([]byte(`[
		{"name":"alsa_output.pci.monitor","description":"Monitor of Speakers","sample_specification":"s16le 2ch 48000Hz"},
		{"name":"ptz_microphone","description":"PTZ_Microphone","sample_specification":"s16le 2ch 48000Hz"},
		{"name":"alsa_input.usb-Allen_Heath_Qu-16.multichannel-input","description":"Qu-16 Multichannel","sample_specification":"s32le 32ch 48000Hz"}]`))
	want := soundSource{"alsa_input.usb-Allen_Heath_Qu-16.multichannel-input", "Qu-16 Multichannel", 32}
	if err != nil || len(list) != 1 || list[0] != want {
		t.Errorf("%+v, %v", list, err)
	}
}

// TestSoundSurvivesClockDrift feeds sound slightly too fast, as a mixer with its own clock
// does, and checks that the delay holds and nothing worse than single samples is skipped.
func TestSoundSurvivesClockDrift(t *testing.T) {
	t.Parallel()
	s := newSound(soundConfig{DelayMS: 100})
	hear := listener{sound: s}
	var sent int
	send := func(n int) {
		samples := make([]stereo, n)
		for i := range samples {
			samples[i] = stereo{int16(sent % 30000), 0}
			sent++
		}
		s.add(samples)
	}
	send(soundRate)
	got := make([]stereo, 1600)
	previous := -1
	for step := range 20000 { // 11 minutes
		send(1600)
		if step%10 == 0 {
			send(5) // 300 parts per million fast
		}
		hear.read(got)
		for i, v := range got {
			now := int(v[0])
			if jump := (now - previous + 30000) % 30000; previous >= 0 && jump != 1 && jump != 2 {
				t.Fatalf("step %d sample %d jumped by %d", step, i, jump)
			}
			previous = now
		}
		late := (sent%30000 - previous + 30000) % 30000
		if ms := late * 1000 / soundRate; ms < 130 || ms > 230 {
			t.Fatalf("step %d: sound is %d ms late", step, ms)
		}
	}
	time.Sleep(350 * time.Millisecond)
	hear.read(got)
	if got[0] != (stereo{}) || got[1599] != (stereo{}) {
		t.Error("a silent source should give silence, not a repeat")
	}
}

// TestYouTubeStream plays YouTube's part: it receives the stream and checks that a flash
// and a beep made at the same moment arrive together.
func TestYouTubeStream(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	port := itoa(freePort(t))
	file := filepath.Join(t.TempDir(), "received.flv")
	youtube := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-listen", "1", "-i",
		"rtmp://127.0.0.1:"+port+"/live2/key", "-c", "copy", file)
	if err := youtube.Start(); err != nil {
		t.Fatal(err)
	}
	defer youtube.Process.Kill()

	begin := time.Now()
	flash := func() bool { return time.Since(begin)%(2*time.Second) < 300*time.Millisecond }
	snd := newSound(soundConfig{})
	stop := make(chan struct{})
	go func() { // the mixer
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		sent := 0
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				samples := make([]stereo, int(time.Since(begin).Seconds()*soundRate)-sent)
				for i := range samples {
					if flash() {
						samples[i] = stereo{int16(12000 * (i/24%2*2 - 1)), int16(12000 * (i/24%2*2 - 1))}
					}
				}
				sent += len(samples)
				snd.add(samples)
			}
		}
	}()
	s := size{320, 180, 30}
	o := startOutput(s, youtubeArgs(s, "rtmp://127.0.0.1:"+port+"/live2", "key"), "key", snd, func(frame []byte) {
		black(frame, s)
		if flash() {
			for i := range s.w * s.h {
				frame[i] = 235
			}
		}
	})
	time.Sleep(11 * time.Second)
	if !o.running() {
		t.Error("not running: " + o.error())
	}
	o.close()
	close(stop)
	done := make(chan error, 1)
	go func() { done <- youtube.Wait() }()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("YouTube wasn't told that the stream ended")
	}

	raw := func(args ...string) []byte {
		out, err := exec.Command("ffmpeg", append([]string{"-nostdin", "-loglevel", "error", "-i", file}, args...)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// When each flash and beep starts, in seconds.
	starts := func(data []byte, perSecond float64, on func(byte) bool) (times []float64) {
		last := -10.0
		for i, v := range data {
			if at := float64(i) / perSecond; on(v) {
				if at-last > 1 {
					times = append(times, at)
				}
				last = at
			}
		}
		return times
	}
	flashes := starts(raw("-vf", "scale=1:1", "-r", "30", "-pix_fmt", "gray", "-f", "rawvideo", "pipe:1"), 30, func(v byte) bool { return v > 128 })
	beeps := starts(raw("-ac", "1", "-ar", "8000", "-af", "aresample=async=1:first_pts=0", "-f", "u8", "pipe:1"), 8000, func(v byte) bool { return v > 150 })
	if len(flashes) < 4 || len(beeps) < 4 {
		t.Fatalf("flashes %v, beeps %v", flashes, beeps)
	}
	matched := 0
	for _, f := range flashes[1:] {
		for _, b := range beeps {
			if d := b - f; d > -0.5 && d < 0.5 {
				matched++
				if d < -0.05 || d > 0.2 { // the 80 ms cushion makes sound slightly late
					t.Errorf("sound is %.0f ms after the picture", d*1000)
				}
			}
		}
	}
	if matched < 3 {
		t.Errorf("flashes %v, beeps %v", flashes, beeps)
	}
	t.Logf("flashes %.2f beeps %.2f", flashes, beeps)
}

func TestQuitAndSecondCopy(t *testing.T) {
	t.Parallel()
	r := newRig(t, "")
	if !isRunning(r.web.URL) {
		t.Error("the running app wasn't recognized")
	}
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if isRunning(other.URL) {
		t.Error("another program was taken for this app")
	}
	r.call("POST", "quit", "", 200)
	select {
	case <-r.app.quit:
	case <-time.After(time.Second):
		t.Error("Quit did nothing")
	}
	for listen, want := range map[string]string{
		"127.0.0.1:8090": "http://127.0.0.1:8090", "0.0.0.0:8090": "http://127.0.0.1:8090", ":80": "http://127.0.0.1:80",
	} {
		if got := pageAddress(listen); got != want {
			t.Errorf("%s: %s", listen, got)
		}
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	r := newRig(t, "")
	file := []byte("a new version")
	sum := sha256.Sum256(file)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	var github *httptest.Server
	github = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/file" {
			w.Write(file)
			return
		}
		type asset map[string]string
		deb := asset{"name": "camera-control_amd64.deb", "browser_download_url": github.URL + "/file", "digest": digest}
		json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "voice-simulator-v9.0.0", "assets": []asset{deb}},
			{"tag_name": "camera-control-v1.0.99", "draft": true, "assets": []asset{deb}},
			{"tag_name": "camera-control-v1.0.20", "assets": []asset{}}, // still uploading
			{"tag_name": "camera-control-v1.0.9", "assets": []asset{deb}},
			{"tag_name": "camera-control-v1.0.10", "assets": []asset{deb}},
		})
	}))
	defer github.Close()

	installed := make(chan string, 1)
	var refuse error
	u := r.app.updates
	u.url, u.version = github.URL, "1.0.10"
	u.install = func(_ context.Context, deb string) error {
		data, _ := os.ReadFile(deb)
		installed <- string(data)
		return refuse
	}
	r.call("POST", "update/check", "", 200)
	if next := u.status().Next; next != "" {
		t.Fatalf("offered %s to the newest version", next)
	}
	r.call("POST", "update", "", 400)
	u.version = "1.0.8"
	r.call("POST", "update/check", "", 200)
	if next := u.status().Next; next != "1.0.10" {
		t.Fatalf("offered %q", next)
	}

	r.app.config.Outputs.YouTubeURL, r.app.config.Outputs.YouTubeKey = "rtmp://127.0.0.1:1/live2", "key"
	r.call("POST", "youtube/start", "", 200)
	r.call("POST", "update", "", 400) // not in the middle of a stream
	r.call("POST", "youtube/stop", "", 200)

	refuse = errors.New("no password")
	r.call("POST", "update", "", 200)
	<-installed
	eventually(t, "refusal shown", func() bool { return u.status().Error == "no password" && !u.busy() })

	refuse = nil
	u.found.digest = "sha256:00"
	r.call("POST", "update", "", 200)
	eventually(t, "damaged download refused", func() bool { return strings.Contains(u.status().Error, "damaged") })
	u.found.digest = digest
	r.call("POST", "update", "", 200)
	if got := <-installed; got != string(file) {
		t.Errorf("installed %q", got)
	}
	if restart := <-r.app.quit; !restart {
		t.Error("should restart after an update")
	}
	r.call("POST", "youtube/start", "", 400)
}

func TestSoundReturnsAfterStalls(t *testing.T) {
	loud := make([]stereo, soundRate/30)
	for i := range loud {
		loud[i] = stereo{1000, 1000}
	}
	snd := newSound(soundConfig{})
	l := listener{sound: snd}
	steps := func(add, read int) (silent int) {
		for range add {
			snd.add(loud)
		}
		for range read {
			heard := make([]stereo, len(loud))
			l.read(heard)
			if heard[0] != loud[0] || heard[len(heard)-1] != loud[0] {
				silent++
			}
		}
		return silent
	}
	play := func(what string) {
		t.Helper()
		for range 10 {
			steps(1, 1)
		}
		for range 30 {
			if steps(1, 1) > 0 {
				t.Fatal("silent after " + what)
			}
		}
	}
	play("starting")
	for _, n := range []int{4, 8, 9, 12, 20, 29} {
		if steps(n, n) > 0 { // the output waited for ffmpeg, then caught up
			t.Errorf("silent while catching up %d steps", n)
		}
		play("the output stalled")
		steps(0, n) // the source lost some sound
		play("the source stalled")
	}
}

func TestChangedDelayIsHeardAtOnce(t *testing.T) {
	snd := newSound(soundConfig{})
	l, plain := listener{sound: snd}, listener{sound: snd, undelayed: true}
	var sent int
	step := func() (delayed, undelayed int) {
		samples := make([]stereo, soundRate/30)
		for i := range samples {
			samples[i] = stereo{int16(sent % 30000), int16(sent / 30000)}
			sent++
		}
		snd.add(samples)
		got := make([]stereo, len(samples))
		at := func(l *listener) int { l.read(got); return sent - (int(got[0][0]) + int(got[0][1])*30000) }
		return at(&l), at(&plain)
	}
	for range 120 {
		step()
	}
	for _, ms := range []int{100, 1500, 1400, 0} {
		snd.configure(soundConfig{DelayMS: ms})
		if delayed, undelayed := step(); delayed-undelayed != ms*soundRate/1000 {
			t.Errorf("%d ms became %d samples", ms, delayed-undelayed)
		}
	}
}

func TestSameDevice(t *testing.T) {
	const mixer = "alsa_input.usb-Allen_Heath_Qu-16-00.multichannel-input"
	if !sameDevice(mixer, "alsa_output.usb-Allen_Heath_Qu-16-00.multichannel-output") {
		t.Error("the mixer wasn't recognized")
	}
	if sameDevice(mixer, "alsa_output.pci-0000_00_1f.3.analog-stereo") || sameDevice("", "") {
		t.Error("other speakers were taken for the mixer")
	}
}

func TestClip(t *testing.T) {
	t.Parallel()
	r := newRig(t, "")
	eventually(t, "picture", func() bool { return r.app.cameras[0].capture.online() })
	r.call("PUT", "delay", `{"delay":2001}`, 400)
	r.call("PUT", "delay", `{"delay":250}`, 200)
	if saved, _ := loadConfig(r.app.path); saved.Outputs.Sound.DelayMS != 250 {
		t.Errorf("saved %+v", saved.Outputs.Sound)
	}
	clip, err := r.app.recordClip(t.Context(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "clip.webm")
	os.WriteFile(file, clip, 0o600)
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name:format=duration", "-of", "csv=p=0", file).Output()
	if lines := strings.Fields(string(out)); err != nil || len(lines) != 3 || lines[0] != "vp8" || lines[1] != "opus" || lines[2] < "1.5" || lines[2] > "2.5" {
		t.Errorf("%q, %v", out, err)
	}
}
