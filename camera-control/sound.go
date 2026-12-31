package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sound from the mixer, read once through PulseAudio or PipeWire and shared by every output.

const (
	soundRate    = 48000
	soundHistory = 4 * soundRate // stereo samples kept, which limits the delay setting
	maxDelayMS   = 2000
	soundMargin  = soundRate * 80 / 1000 // cushion for sound that arrives in lumps
)

type soundConfig struct {
	Source   string `json:"source"` // PulseAudio source name; empty for no sound
	Channels int    `json:"channels"`
	Left     int    `json:"left"` // counted from 1
	Right    int    `json:"right"`
	DelayMS  int    `json:"delay"` // holds the sound back to match the slower camera picture
}

func (c soundConfig) check() error {
	if c.DelayMS < 0 || c.DelayMS > maxDelayMS {
		return fmt.Errorf("The sound delay must be from 0 to %d ms", maxDelayMS)
	}
	if c.Source == "" {
		return nil
	}
	if strings.HasPrefix(c.Source, "-") || c.Channels < 1 || c.Channels > 32 {
		return errors.New("Choose a sound source from the list")
	}
	if c.Left < 1 || c.Right < 1 || c.Left > c.Channels || c.Right > c.Channels {
		return fmt.Errorf("This sound source has channels 1 to %d", c.Channels)
	}
	return nil
}

type stereo [2]int16

// sound holds the last few seconds of the mix.
type sound struct {
	mu       sync.Mutex
	ring     []stereo
	written  int64 // samples ever received
	lastData time.Time
	delay    int64
	peaks    [10]int16 // loudest sample in each of the last ten 30 ms steps, for the meter
	capture  *worker
	config   soundConfig
}

func newSound(c soundConfig) *sound {
	s := &sound{ring: make([]stereo, soundHistory)}
	s.configure(c)
	return s
}

// configure changes the source or delay without disturbing what is being streamed.
func (s *sound) configure(c soundConfig) {
	s.mu.Lock()
	old, previous := s.capture, s.config
	s.config, s.delay = c, int64(c.DelayMS)*soundRate/1000
	s.mu.Unlock()
	c.DelayMS, previous.DelayMS = 0, 0
	if c == previous {
		return
	}
	if old != nil {
		old.close()
	}
	var next *worker
	if c.Source != "" {
		next = &worker{}
		next.start(func(ctx context.Context) error { return s.record(ctx, next, c) })
	}
	s.mu.Lock()
	s.capture = next
	s.mu.Unlock()
}

func (s *sound) close() { s.configure(soundConfig{}) }

func (s *sound) record(parent context.Context, w *worker, c soundConfig) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// No remapping: channel 17 of the mixer must stay channel 17.
	cmd := exec.CommandContext(ctx, "parec", "--device="+c.Source, "--raw", "--format=s16le",
		fmt.Sprintf("--rate=%d", soundRate), fmt.Sprintf("--channels=%d", c.Channels),
		"--no-remap", "--no-remix", "--latency-msec=30")
	cmd.Stderr = &errorLines{w: w}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	frame := c.Channels * 2
	buf := make([]byte, frame*soundRate/100)
	samples := make([]stereo, soundRate/100)
	for {
		if _, err := io.ReadFull(out, buf); err != nil {
			break
		}
		for i := range samples {
			at := func(channel int) int16 {
				p := i*frame + (channel-1)*2
				return int16(uint16(buf[p]) | uint16(buf[p+1])<<8)
			}
			samples[i] = stereo{at(c.Left), at(c.Right)}
		}
		w.setError("")
		s.add(samples)
	}
	cancel()
	cmd.Wait()
	if parent.Err() == nil && w.error() == "" {
		return errors.New("The sound source stopped")
	}
	return nil
}

func (s *sound) add(samples []stereo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range samples {
		s.ring[s.written%soundHistory] = v
		if s.written%(soundRate*3/100) == 0 {
			s.peaks[s.written/(soundRate*3/100)%10] = 0
		}
		peak := &s.peaks[s.written/(soundRate*3/100)%10]
		*peak = max(*peak, v[0], v[1], -max(v[0], -32767), -max(v[1], -32767))
		s.written++
	}
	s.lastData = time.Now()
}

func (s *sound) working() bool { return time.Since(s.lastData) < 300*time.Millisecond }

// status returns the meter level from 0 to 1, and what is wrong if anything.
func (s *sound) status() (level float64, problem string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.working() {
		return float64(slices.Max(s.peaks[:])) / 32767, ""
	}
	if s.capture != nil {
		if problem = s.capture.error(); problem == "" {
			problem = "No sound from the source yet"
		}
	}
	return 0, problem
}

// listener is one output's place in the sound.
type listener struct {
	sound     *sound
	undelayed bool  // ignores the delay setting
	delay     int64 // the delay when it last read
	next      int64 // 0 means it must find its place
	dry       int   // reads in a row that wanted sound from the future
}

// read fills dst with the sound that belongs with the current picture, or with silence.
//
// The mixer's clock and this computer's clock never agree exactly. When they drift apart,
// this skips or repeats a single sample at a time, which can't be heard.
func (l *listener) read(dst []stereo) {
	s := l.sound
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(dst)
	if !s.working() {
		return
	}
	delay := s.delay
	if l.undelayed {
		delay = 0
	}
	if l.next != 0 {
		l.next -= delay - l.delay // a changed delay takes effect at once
	}
	l.delay = delay
	n := int64(len(dst))
	target := s.written - delay - soundMargin - n
	if l.next+n > s.written {
		l.dry++
	} else {
		l.dry = 0
	}
	switch off := l.next - target; {
	// Just started, or the source lost some sound, or this output is too far behind. An output that
	// is less than a second behind catches up by itself, so moving it here would put it ahead.
	case l.next == 0 || l.dry > 5 || off < -soundRate*5/4:
		l.next, l.dry = target, 0
	case off > soundRate*4/100:
		l.next--
	case off < -soundRate*4/100:
		l.next++
	}
	for i := range dst {
		if at := l.next + int64(i); at >= 0 && at < s.written && at >= s.written-soundHistory {
			dst[i] = s.ring[at%soundHistory]
		}
	}
	l.next += n
}

type soundSource struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Channels int    `json:"channels"`
}

func pactl(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "pactl", args...).Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("Sound needs the pulseaudio-utils package: sudo apt install pulseaudio-utils")
	} else if err != nil {
		return nil, errors.New("This computer's sound system isn't running for this user")
	}
	return out, nil
}

func soundSources() ([]soundSource, error) {
	out, err := pactl("--format=json", "list", "sources")
	if err != nil {
		return nil, err
	}
	return parseSources(out)
}

// speakersAreMixer tells whether this computer plays its own sound into the mixer.
func speakersAreMixer(source string) bool {
	out, err := pactl("--format=json", "info")
	var info struct {
		Speakers string `json:"default_sink_name"`
	}
	return err == nil && json.Unmarshal(out, &info) == nil && sameDevice(source, info.Speakers)
}

// sameDevice compares names such as alsa_input.usb-Mixer-00.multichannel-input and
// alsa_output.usb-Mixer-00.multichannel-output.
func sameDevice(source, sink string) bool {
	in, ok := strings.CutPrefix(source, "alsa_input.")
	out, ok2 := strings.CutPrefix(sink, "alsa_output.")
	i, j := strings.LastIndex(in, "."), strings.LastIndex(out, ".")
	return ok && ok2 && i > 0 && j > 0 && in[:i] == out[:j]
}

func parseSources(data []byte) ([]soundSource, error) {
	var all []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Spec        string `json:"sample_specification"` // such as "s32le 32ch 48000Hz"
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, errors.New("Couldn't read the list of sound sources")
	}
	list := []soundSource{}
	for _, a := range all {
		if a.Name == zoomMic || strings.HasSuffix(a.Name, ".monitor") {
			continue // what the computer itself is playing, or our own output
		}
		s := soundSource{Name: a.Name, Label: a.Description, Channels: 2}
		for _, field := range strings.Fields(a.Spec) {
			if count, ok := strings.CutSuffix(field, "ch"); ok {
				s.Channels, _ = strconv.Atoi(count)
			}
		}
		list = append(list, s)
	}
	return list, nil
}

const zoomSink, zoomMic = "ptz_mix", "ptz_microphone"

// openZoomMic makes a microphone that Zoom can choose. The returned function removes it.
func openZoomMic() (func(), error) {
	var modules []string
	remove := func() {
		for _, id := range slices.Backward(modules) {
			pactl("unload-module", id)
		}
	}
	existing, err := pactl("list", "short", "sources")
	if err != nil {
		return nil, err
	}
	if strings.Contains(string(existing), zoomMic) { // left behind by a crash
		return remove, nil
	}
	for _, args := range [][]string{
		{"module-null-sink", "sink_name=" + zoomSink, "rate=48000", "channels=2", "sink_properties=device.description=PTZ_Mix"},
		{"module-remap-source", "master=" + zoomSink + ".monitor", "source_name=" + zoomMic, "source_properties=device.description=PTZ_Microphone"},
	} {
		id, err := pactl(append([]string{"load-module"}, args...)...)
		if err != nil {
			remove()
			return nil, errors.New("Couldn't create the microphone for Zoom")
		}
		modules = append(modules, strings.TrimSpace(string(id)))
	}
	return remove, nil
}
