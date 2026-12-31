package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed static
var staticFiles embed.FS

const (
	maxCameras = 4
	maxPresets = 6
)

type cameraConfig struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	URL      string `json:"url"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"` // 0 means the protocol's usual port
	Username string `json:"username"`
	Password string `json:"password,omitempty"` // never sent to the browser

	Shots [maxPresets]string `json:"shots"` // names of the positions saved in the camera; empty if unused
}

type config struct {
	Cameras [maxCameras]*cameraConfig `json:"cameras"`
	Live    int                       `json:"live"` // index into Cameras
	Outputs outputConfig              `json:"outputs"`
	ZoomOn  bool                      `json:"zoomOn"`
}

// outputConfig is where the picture and sound go. Any mix of the three can run at once.
type outputConfig struct {
	Sound      soundConfig `json:"sound"`
	YouTubeURL string      `json:"youtubeUrl"`
	YouTubeKey string      `json:"youtubeKey,omitempty"` // never sent to the browser
	ZoomDevice string      `json:"zoomDevice"`
	OBS        string      `json:"obs"` // empty when OBS isn't used
}

func defaultConfig() config {
	return config{Outputs: outputConfig{
		YouTubeURL: "rtmps://a.rtmps.youtube.com:443/live2",
		ZoomDevice: "/dev/video10",
	}}
}

type camera struct {
	link    *link
	mover   *mover
	capture *capture
}

func (c *camera) close() {
	if c != nil {
		c.mover.close()
		c.capture.close()
	}
}

type app struct {
	size size
	path string // where settings are saved; empty in demo mode

	quit    chan bool // gets a value when the app should stop; true means start again
	updates *updater
	editMu  sync.Mutex // one settings change at a time
	clipMu  sync.Mutex // one recording at a time

	mu      sync.RWMutex
	config  config
	cameras [maxCameras]*camera
	sound   *sound
	youtube *output // nil when off, like the two below
	obs     *output
	zoom    *output
	zoomMic func() // removes Zoom's microphone
}

func newApp(c config, s size, path string) *app {
	a := &app{config: c, size: s, path: path, sound: newSound(c.Outputs.Sound), quit: make(chan bool, 1), updates: newUpdater()}
	for i, cc := range c.Cameras {
		if cc != nil {
			a.cameras[i] = a.openCamera(*cc)
		}
	}
	if c.Outputs.OBS != "" {
		a.obs = a.startOutput(obsArgs(s, c.Outputs.OBS), "")
	}
	// YouTube never starts by itself: a restart midweek shouldn't put anyone on the internet.
	if c.ZoomOn {
		if err := a.startZoom(); err != nil {
			log.Print("Zoom camera: ", err)
		}
	}
	return a
}

const clipLength = 8 * time.Second // the page counts down from this too

func (a *app) startOutput(args []string, secret string) *output {
	return startOutput(a.size, args, secret, a.sound, a.fillPicture)
}

func (a *app) openCamera(c cameraConfig) *camera {
	l := newLink(c.Host, c.Protocol, c.Port)
	return &camera{link: l, mover: newMover(l), capture: startCapture(c.videoURL(), a.size)}
}

func (a *app) close() {
	for _, c := range a.cameras {
		c.close()
	}
	for _, o := range []*output{a.youtube, a.obs, a.zoom} {
		o.close()
	}
	if a.zoomMic != nil {
		a.zoomMic()
	}
	a.sound.close()
}

// fillPicture gives the outputs the live camera. If that camera drops out, its last picture stays.
func (a *app) fillPicture(frame []byte) {
	a.mu.RLock()
	c := a.cameras[a.config.Live]
	a.mu.RUnlock()
	if c == nil || !c.capture.copyFrame(frame) {
		black(frame, a.size)
	}
}

func loadConfig(path string) (config, error) {
	c := defaultConfig()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err != nil {
		return c, fmt.Errorf("can't read settings in %s: %w", path, err)
	}
	for _, cam := range c.Cameras {
		if cam != nil {
			if err := cam.check(); err != nil {
				return c, fmt.Errorf("settings in %s: %w", path, err)
			}
		}
	}
	if c.Live < 0 || c.Live >= maxCameras {
		c.Live = 0
	}
	return c, c.Outputs.check()
}

// save writes the settings, which hold camera passwords, so only this user can read them.
func (a *app) save(c config) error {
	if a.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(a.path), 0o700)
	}
	if err == nil {
		err = os.WriteFile(a.path+".new", data, 0o600)
	}
	if err == nil {
		err = os.Rename(a.path+".new", a.path)
	}
	if err != nil {
		return fmt.Errorf("Couldn't save the settings: %w", err)
	}
	return nil
}

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)

func (c *cameraConfig) check() error {
	c.Name, c.Host, c.URL = strings.TrimSpace(c.Name), strings.TrimSpace(c.Host), strings.TrimSpace(c.URL)
	if c.Name == "" || len(c.Name) > 40 {
		return errors.New("Give the camera a name of up to 40 characters")
	}
	if !hostPattern.MatchString(c.Host) {
		return errors.New("Enter the camera's IP address, such as 192.168.1.21")
	}
	if _, ok := protocols[c.Protocol]; !ok {
		return errors.New("Choose a control type")
	}
	if c.Port < 0 || c.Port > 65535 {
		return errors.New("The control port must be between 1 and 65535")
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || (u.Scheme != "rtsp" && u.Scheme != "udp") {
		return errors.New("The video address must start with rtsp://")
	}
	if u.User != nil { // pasted as rtsp://user:password@...
		c.Username = u.User.Username()
		c.Password, _ = u.User.Password()
		u.User = nil
		c.URL = u.String()
	}
	return nil
}

// videoURL is the address with the login that ffmpeg needs.
func (c *cameraConfig) videoURL() string {
	u, err := url.Parse(c.URL)
	if err != nil || c.Username == "" {
		return c.URL
	}
	u.User = url.UserPassword(c.Username, c.Password)
	return u.String()
}

var (
	devicePattern = regexp.MustCompile(`^/dev/video\d+$`)
	keyPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]*$`)
)

func (o *outputConfig) check() error {
	for _, field := range []*string{&o.YouTubeURL, &o.YouTubeKey, &o.ZoomDevice, &o.OBS} {
		*field = strings.TrimSpace(*field)
	}
	if err := o.Sound.check(); err != nil {
		return err
	}
	u, err := url.Parse(o.YouTubeURL)
	if err != nil || (u.Scheme != "rtmp" && u.Scheme != "rtmps") || !hostPattern.MatchString(u.Hostname()) {
		return errors.New("The YouTube address must start with rtmps://")
	}
	if !keyPattern.MatchString(o.YouTubeKey) {
		return errors.New("That doesn't look like a YouTube stream key. Copy it again from YouTube Studio")
	}
	if !devicePattern.MatchString(o.ZoomDevice) {
		return errors.New("The Zoom camera device must look like /dev/video10")
	}
	if o.OBS == "" {
		return nil
	}
	u, err = url.Parse(o.OBS)
	if err == nil && u.Scheme == "udp" && hostPattern.MatchString(u.Hostname()) && u.Path == "" && u.RawQuery == "" {
		if port, err := strconv.Atoi(u.Port()); err == nil && port > 0 && port < 65536 {
			return nil
		}
	}
	return errors.New("The OBS address must look like udp://192.168.1.50:5000")
}

var errUpdating = errors.New("Wait for the update to finish")

type badRequest struct{ error }

func (a *app) setCamera(i int, c *cameraConfig) error {
	a.editMu.Lock()
	defer a.editMu.Unlock()
	a.mu.RLock()
	next, old := a.config, a.cameras[i]
	a.mu.RUnlock()
	if c != nil {
		if err := c.check(); err != nil {
			return badRequest{err}
		}
		// The browser never sees the saved password, so blank means unchanged.
		c.Shots = [maxPresets]string{}
		if before := next.Cameras[i]; before != nil {
			c.Shots = before.Shots
			if c.Password == "" && c.Username == before.Username {
				c.Password = before.Password
			}
		}
	}
	next.Cameras[i] = c
	if err := a.save(next); err != nil {
		return err
	}
	old.close() // before opening the new one: some cameras allow a single control connection
	var opened *camera
	if c != nil {
		opened = a.openCamera(*c)
	}
	a.mu.Lock()
	a.config, a.cameras[i] = next, opened
	a.mu.Unlock()
	return nil
}

// nameShot names a saved shot. An empty name deletes it from the list.
func (a *app) nameShot(i, number int, name string) error {
	a.editMu.Lock()
	defer a.editMu.Unlock()
	a.mu.RLock()
	next := a.config
	a.mu.RUnlock()
	if next.Cameras[i] == nil {
		return badRequest{errors.New("No such camera")}
	}
	c := *next.Cameras[i]
	c.Shots[number-1] = name
	next.Cameras[i] = &c
	if err := a.save(next); err != nil {
		return err
	}
	a.mu.Lock()
	a.config = next
	a.mu.Unlock()
	return nil
}

func (a *app) setLive(i int) error {
	a.editMu.Lock()
	defer a.editMu.Unlock()
	a.mu.Lock()
	if a.cameras[i] == nil || !a.cameras[i].capture.online() {
		a.mu.Unlock()
		return badRequest{errors.New("That camera has no picture, so it can't go live")}
	}
	a.config.Live = i
	next := a.config
	a.mu.Unlock()
	return a.save(next)
}

func (a *app) setOutputs(o outputConfig) error {
	a.editMu.Lock()
	defer a.editMu.Unlock()
	if err := o.check(); err != nil {
		return badRequest{err}
	}
	a.mu.RLock()
	next, oldOBS, youtubeOn, zoomOn := a.config, a.obs, a.youtube != nil, a.zoom != nil
	a.mu.RUnlock()
	before := next.Outputs
	if o.YouTubeKey == "" { // the browser never sees the saved key, so blank means unchanged
		o.YouTubeKey = before.YouTubeKey
	}
	if youtubeOn && (o.YouTubeURL != before.YouTubeURL || o.YouTubeKey != before.YouTubeKey) {
		return badRequest{errors.New("Stop YouTube before changing its address or key")}
	}
	if zoomOn && o.ZoomDevice != before.ZoomDevice {
		return badRequest{errors.New("Stop the Zoom camera before changing its device")}
	}
	next.Outputs = o
	if err := a.save(next); err != nil {
		return err
	}
	a.sound.configure(o.Sound)
	obs := oldOBS
	if o.OBS != before.OBS {
		oldOBS.close()
		obs = nil
		if o.OBS != "" {
			obs = a.startOutput(obsArgs(a.size, o.OBS), "")
		}
	}
	a.mu.Lock()
	a.config, a.obs = next, obs
	a.mu.Unlock()
	return nil
}

func (a *app) setDelay(ms int) error {
	a.editMu.Lock()
	defer a.editMu.Unlock()
	a.mu.RLock()
	next := a.config
	a.mu.RUnlock()
	next.Outputs.Sound.DelayMS = ms
	if err := next.Outputs.Sound.check(); err != nil {
		return badRequest{err}
	}
	if err := a.save(next); err != nil {
		return err
	}
	a.sound.configure(next.Outputs.Sound)
	a.mu.Lock()
	a.config = next
	a.mu.Unlock()
	return nil
}

// recordClip records what the outputs are sent, but without the sound delay. The page adds
// the delay while it plays the clip, so that it can be adjusted by ear.
func (a *app) recordClip(ctx context.Context, length time.Duration) ([]byte, error) {
	if !a.clipMu.TryLock() {
		return nil, badRequest{errors.New("A clip is already being recorded")}
	}
	defer a.clipMu.Unlock()
	dir, err := os.MkdirTemp("", "camera-control-clip")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "clip.webm")
	ctx, cancel := context.WithTimeout(ctx, length)
	defer cancel()
	o := &output{size: a.size, args: clipArgs(file), hear: listener{sound: a.sound, undelayed: true}, fill: a.fillPicture}
	if err := o.session(ctx); err != nil {
		return nil, err
	}
	if problem := o.error(); problem != "" {
		return nil, errors.New(problem)
	}
	return os.ReadFile(file)
}

func (a *app) setYouTube(on bool) error {
	a.editMu.Lock()
	defer a.editMu.Unlock()
	a.mu.RLock()
	current, o := a.youtube, a.config.Outputs
	a.mu.RUnlock()
	if on == (current != nil) {
		return nil
	}
	if on && a.updates.busy() {
		return badRequest{errUpdating}
	}
	var next *output
	if on {
		if o.YouTubeKey == "" {
			return badRequest{errors.New("Add your YouTube stream key in Settings first")}
		}
		next = a.startOutput(youtubeArgs(a.size, o.YouTubeURL, o.YouTubeKey), o.YouTubeKey)
	}
	current.close()
	a.mu.Lock()
	a.youtube = next
	a.mu.Unlock()
	return nil
}

// startZoom runs at startup or with editMu held.
func (a *app) startZoom() error {
	device := a.config.Outputs.ZoomDevice
	if _, err := os.Stat(device); err != nil {
		return badRequest{fmt.Errorf("%s doesn't exist yet. Follow \"Set up Zoom\" in the README once on this computer", device)}
	}
	remove, err := openZoomMic()
	if err != nil {
		return badRequest{err}
	}
	o := a.startOutput(zoomArgs(device), "")
	a.mu.Lock()
	a.zoom, a.zoomMic = o, remove
	a.mu.Unlock()
	return nil
}

func (a *app) setZoom(on bool) error {
	a.editMu.Lock()
	defer a.editMu.Unlock()
	a.mu.RLock()
	current, remove, next := a.zoom, a.zoomMic, a.config
	a.mu.RUnlock()
	if on != (current != nil) {
		if on && a.updates.busy() {
			return badRequest{errUpdating}
		}
		if on {
			if err := a.startZoom(); err != nil {
				return err
			}
		} else {
			current.close()
			remove()
			a.mu.Lock()
			a.zoom, a.zoomMic = nil, nil
			a.mu.Unlock()
		}
	}
	next.ZoomOn = on // so the Zoom camera comes back after a restart
	if err := a.save(next); err != nil {
		return err
	}
	a.mu.Lock()
	a.config = next
	a.mu.Unlock()
	return nil
}

type cameraStatus struct {
	cameraConfig
	Online bool   `json:"online"`
	Error  string `json:"error"`
}

type outputStatus struct {
	On      bool   `json:"on"`
	Running bool   `json:"running"`
	Error   string `json:"error"`
}

func (o *output) status() outputStatus {
	if o == nil {
		return outputStatus{}
	}
	return outputStatus{true, o.running(), o.error()}
}

func (a *app) stop(restart bool) {
	select {
	case a.quit <- restart:
	default:
	}
}

func (o *output) close() {
	if o != nil {
		o.worker.close()
	}
}

func (a *app) status() any {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cams := make([]*cameraStatus, maxCameras)
	for i, c := range a.cameras {
		if c != nil {
			cams[i] = &cameraStatus{*a.config.Cameras[i], c.capture.online(), c.capture.error()}
			cams[i].Password = ""
		}
	}
	settings := a.config.Outputs
	hasKey := settings.YouTubeKey != ""
	settings.YouTubeKey = ""
	level, problem := a.sound.status()
	return map[string]any{"cameras": cams, "live": a.config.Live, "settings": settings, "hasKey": hasKey,
		"sound":   map[string]any{"level": level, "error": problem},
		"youtube": a.youtube.status(), "zoom": a.zoom.status(), "obs": a.obs.status(), "update": a.updates.status()}
}

// newCameras leaves out the ones already set up.
func (a *app) newCameras(found []foundCamera) []foundCamera {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return slices.DeleteFunc(found, func(f foundCamera) bool {
		return slices.ContainsFunc(a.config.Cameras[:], func(c *cameraConfig) bool { return c != nil && c.Host == f.Host })
	})
}

func respond(w http.ResponseWriter, value any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		code := http.StatusBadGateway // the camera's fault
		if errors.As(err, &badRequest{}) {
			code = http.StatusBadRequest
		}
		w.WriteHeader(code)
		value = map[string]string{"error": err.Error()}
	} else if value == nil {
		value = map[string]bool{"ok": true}
	}
	json.NewEncoder(w).Encode(value)
}

func readBody(r *http.Request, into any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(into); err != nil {
		return badRequest{errors.New("The request wasn't understood")}
	}
	return nil
}

func unit(v, low float64) bool { return !math.IsNaN(v) && v >= low && v <= 1 }

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFiles, "static")
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.status(), nil)
	})
	mux.HandleFunc("PUT /api/outputs", func(w http.ResponseWriter, r *http.Request) {
		var body outputConfig
		err := readBody(r, &body)
		if err == nil {
			err = a.setOutputs(body)
		}
		respond(w, nil, err)
	})
	for name, set := range map[string]func(bool) error{"youtube": a.setYouTube, "zoom": a.setZoom} {
		mux.HandleFunc("POST /api/"+name+"/start", func(w http.ResponseWriter, r *http.Request) { respond(w, nil, set(true)) })
		mux.HandleFunc("POST /api/"+name+"/stop", func(w http.ResponseWriter, r *http.Request) { respond(w, nil, set(false)) })
	}
	mux.HandleFunc("PUT /api/delay", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Delay int }
		err := readBody(r, &body)
		if err == nil {
			err = a.setDelay(body.Delay)
		}
		respond(w, nil, err)
	})
	mux.HandleFunc("POST /api/clip", func(w http.ResponseWriter, r *http.Request) {
		clip, err := a.recordClip(r.Context(), clipLength)
		if err != nil {
			respond(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "video/webm")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(clip)
	})
	mux.HandleFunc("GET /api/speakers", func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		source := a.config.Outputs.Sound.Source
		a.mu.RUnlock()
		respond(w, map[string]bool{"mixer": speakersAreMixer(source)}, nil)
	})
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, nil)
		a.stop(false)
	})
	mux.HandleFunc("POST /api/update", func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, a.startUpdate())
	})
	mux.HandleFunc("POST /api/update/check", func(w http.ResponseWriter, r *http.Request) {
		if a.updates.version == "" {
			respond(w, nil, badRequest{errors.New("This copy wasn't installed from a release, so it can't update itself")})
			return
		}
		respond(w, nil, a.updates.check(r.Context()))
	})
	mux.HandleFunc("GET /api/sources", func(w http.ResponseWriter, r *http.Request) {
		list, err := soundSources()
		respond(w, list, err)
	})
	mux.HandleFunc("POST /api/discover", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.newCameras(discover(r.Context())), nil)
	})
	mux.HandleFunc("POST /api/lookup", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Host, Address, Username, Password string }
		err := readBody(r, &body)
		var found map[string]string
		if err == nil && !hostPattern.MatchString(body.Host) {
			err = badRequest{errors.New("No such camera")}
		}
		if err == nil {
			var video string
			if video, err = videoAddress(r.Context(), body.Address, body.Username, body.Password); err == nil {
				found = map[string]string{"url": video, "protocol": detectControl(body.Host)}
			}
		}
		respond(w, found, err)
	})

	slot := func(r *http.Request) (int, error) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil || n < 1 || n > maxCameras {
			return 0, badRequest{errors.New("No such camera")}
		}
		return n - 1, nil
	}
	// on registers an action that needs a camera to be set up.
	on := func(pattern string, action func(*http.Request, *camera) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			i, err := slot(r)
			var value any
			if err == nil {
				a.mu.RLock()
				c := a.cameras[i]
				a.mu.RUnlock()
				if c == nil {
					err = badRequest{errors.New("No such camera")}
				} else {
					value, err = action(r, c)
				}
			}
			respond(w, value, err)
		})
	}

	mux.HandleFunc("PUT /api/cameras/{n}", func(w http.ResponseWriter, r *http.Request) {
		i, err := slot(r)
		var body cameraConfig
		if err == nil {
			err = readBody(r, &body)
		}
		if err == nil {
			err = a.setCamera(i, &body)
		}
		respond(w, nil, err)
	})
	mux.HandleFunc("DELETE /api/cameras/{n}", func(w http.ResponseWriter, r *http.Request) {
		i, err := slot(r)
		if err == nil {
			err = a.setCamera(i, nil)
		}
		respond(w, nil, err)
	})
	mux.HandleFunc("POST /api/cameras/{n}/live", func(w http.ResponseWriter, r *http.Request) {
		i, err := slot(r)
		if err == nil {
			err = a.setLive(i)
		}
		respond(w, nil, err)
	})
	mux.HandleFunc("GET /api/cameras/{n}/preview.jpg", func(w http.ResponseWriter, r *http.Request) {
		i, err := slot(r)
		var jpeg []byte
		if err == nil {
			a.mu.RLock()
			c := a.cameras[i]
			a.mu.RUnlock()
			if c != nil {
				jpeg = c.capture.preview()
			}
		}
		if jpeg == nil {
			http.Error(w, "no picture yet", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(jpeg)
	})
	on("POST /api/cameras/{n}/move", func(r *http.Request, c *camera) (any, error) {
		var m motion
		if err := readBody(r, &m); err != nil {
			return nil, err
		}
		if !unit(m.Pan, -1) || !unit(m.Tilt, -1) || !unit(m.Zoom, -1) {
			return nil, badRequest{errors.New("Speeds run from -1 to 1")}
		}
		return nil, c.mover.move(m)
	})
	on("GET /api/cameras/{n}/zoom", func(r *http.Request, c *camera) (any, error) {
		level, err := c.link.zoomLevel()
		return map[string]float64{"level": level}, err
	})
	on("POST /api/cameras/{n}/zoom", func(r *http.Request, c *camera) (any, error) {
		var body struct{ Level float64 }
		if err := readBody(r, &body); err != nil {
			return nil, err
		}
		if !unit(body.Level, 0) {
			return nil, badRequest{errors.New("Zoom runs from 0 to 1")}
		}
		_, err := c.link.send(zoomToCmd(body.Level), false)
		return nil, err
	})
	shot := func(r *http.Request) (int, error) {
		number, err := strconv.Atoi(r.PathValue("shot"))
		if err != nil || number < 1 || number > maxPresets {
			return 0, badRequest{errors.New("No such shot")}
		}
		return number, nil
	}
	on("POST /api/cameras/{n}/shots/{shot}/recall", func(r *http.Request, c *camera) (any, error) {
		number, err := shot(r)
		if err == nil {
			_, err = c.link.send(presetCmd(number, false), false)
		}
		return nil, err
	})
	on("PUT /api/cameras/{n}/shots/{shot}", func(r *http.Request, c *camera) (any, error) {
		number, err := shot(r)
		if err != nil {
			return nil, err
		}
		var body struct {
			Name     string
			Position bool // also save where the camera points now
		}
		if err := readBody(r, &body); err != nil {
			return nil, err
		}
		body.Name = strings.TrimSpace(body.Name)
		if len([]rune(body.Name)) > 30 || (body.Position && body.Name == "") {
			return nil, badRequest{errors.New("Give the shot a name of up to 30 characters")}
		}
		if body.Position {
			if _, err := c.link.send(presetCmd(number, true), false); err != nil {
				return nil, err
			}
		}
		i, _ := slot(r)
		return nil, a.nameShot(i, number, body.Name)
	})
	on("POST /api/cameras/{n}/home", func(r *http.Request, c *camera) (any, error) {
		_, err := c.link.send(homeCmd, false)
		return nil, err
	})
	on("POST /api/cameras/{n}/autofocus", func(r *http.Request, c *camera) (any, error) {
		_, err := c.link.send(autofocusCmd, false)
		return nil, err
	})
	return sameSiteOnly(mux)
}

// sameSiteOnly keeps other web pages open in the operator's browser from steering the
// cameras. There is no login, so the host and origin checks matter.
func sameSiteOnly(next http.Handler) http.Handler {
	computer, _ := os.Hostname()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		known := net.ParseIP(host) != nil || host == "localhost" ||
			strings.EqualFold(strings.TrimSuffix(host, ".local"), computer)
		origin := r.Header.Get("Origin")
		if !known || (origin != "" && origin != "http://"+r.Host) {
			http.Error(w, "Open this page by the computer's IP address", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
