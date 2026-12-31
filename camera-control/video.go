package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	stallTimeout = 8 * time.Second
	previewFPS   = 10
)

var passwordInURL = regexp.MustCompile(`(\w+://[^:/@\s]*):[^@/\s]*@`)

func redact(s string) string { return passwordInURL.ReplaceAllString(s, "$1:***@") }

type size struct{ w, h, fps int }

func (s size) frameBytes() int { return s.w * s.h * 3 / 2 }

// worker keeps one ffmpeg running until closed.
type worker struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	lastErr string
}

func (w *worker) start(session func(context.Context) error) {
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel, w.done = cancel, make(chan struct{})
	go func() {
		defer close(w.done)
		for ctx.Err() == nil {
			if err := session(ctx); err != nil {
				w.setError(err.Error())
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
}

func (w *worker) close() {
	w.cancel()
	<-w.done
}

func (w *worker) setError(s string) {
	w.mu.Lock()
	w.lastErr = s
	w.mu.Unlock()
}

func (w *worker) error() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastErr
}

// errorLines records a program's complaints, without passwords or the stream key.
type errorLines struct {
	w      *worker
	secret string
}

func (e *errorLines) Write(p []byte) (int, error) {
	for _, line := range strings.Split(string(p), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if e.secret != "" {
				line = strings.ReplaceAll(line, e.secret, "***")
			}
			e.w.setError(redact(line))
		}
	}
	return len(p), nil
}

// capture reads one camera: full-size frames for OBS and small JPEGs for the browser.
type capture struct {
	worker
	url  string
	size size

	frameMu   sync.Mutex
	frame     []byte
	jpeg      []byte
	lastFrame time.Time
}

func startCapture(url string, s size) *capture {
	c := &capture{url: url, size: s}
	c.start(c.session)
	return c
}

func (c *capture) online() bool {
	c.frameMu.Lock()
	defer c.frameMu.Unlock()
	return time.Since(c.lastFrame) < 2*time.Second
}

// copyFrame leaves dst alone if the camera has never sent a picture.
func (c *capture) copyFrame(dst []byte) bool {
	c.frameMu.Lock()
	defer c.frameMu.Unlock()
	return c.frame != nil && copy(dst, c.frame) > 0
}

func (c *capture) preview() []byte {
	c.frameMu.Lock()
	defer c.frameMu.Unlock()
	return c.jpeg
}

func (c *capture) args() []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error",
		"-fflags", "nobuffer", "-flags", "low_delay", "-analyzeduration", "2000000"}
	if strings.HasPrefix(c.url, "rtsp") {
		args = append(args, "-rtsp_transport", "tcp")
	}
	w, h := c.size.w, c.size.h
	graph := fmt.Sprintf("[0:v]fps=%d,scale=%d:%d:force_original_aspect_ratio=decrease,"+
		"pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,format=yuv420p,split[full][s];"+
		"[s]fps=%d,scale=640:-2,format=yuvj420p[small]", c.size.fps, w, h, w, h, previewFPS)
	return append(args, "-i", c.url, "-filter_complex", graph,
		"-map", "[full]", "-f", "rawvideo", "pipe:1",
		"-map", "[small]", "-c:v", "mjpeg", "-q:v", "6", "-f", "mjpeg", "pipe:3")
}

func (c *capture) session(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", c.args()...)
	cmd.Stderr = &errorLines{w: &c.worker}
	full, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	small, smallWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	defer small.Close()
	cmd.ExtraFiles = []*os.File{smallWrite}
	err = cmd.Start()
	smallWrite.Close()
	if err != nil {
		return err
	}
	stall := time.AfterFunc(stallTimeout, func() {
		c.setError("No video from the camera")
		cancel()
	})
	defer stall.Stop()
	go c.readPreviews(small)

	next := make([]byte, c.size.frameBytes())
	for {
		if _, err := io.ReadFull(full, next); err != nil {
			break
		}
		stall.Reset(stallTimeout)
		c.setError("")
		c.frameMu.Lock()
		if c.frame == nil {
			c.frame = make([]byte, len(next))
		}
		c.frame, next = next, c.frame
		c.lastFrame = time.Now()
		c.frameMu.Unlock()
	}
	cancel()
	cmd.Wait()
	return nil
}

func (c *capture) readPreviews(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(nil, 4<<20)
	scanner.Split(func(data []byte, _ bool) (int, []byte, error) {
		if end := bytes.Index(data, []byte{0xFF, 0xD9}); end >= 0 {
			return end + 2, data[:end+2], nil
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		c.frameMu.Lock()
		c.jpeg = bytes.Clone(scanner.Bytes())
		c.frameMu.Unlock()
	}
}

// output sends the chosen camera and the mixer's sound to one place: YouTube, Zoom or OBS.
// It keeps running when cameras are switched.
type output struct {
	worker
	size   size
	args   []string // ffmpeg's arguments after the two inputs
	secret string   // kept out of error messages
	sound  *sound
	fill   func(frame []byte)

	timeMu    sync.Mutex
	lastWrite time.Time
}

func startOutput(s size, args []string, secret string, snd *sound, fill func([]byte)) *output {
	o := &output{size: s, args: args, secret: secret, sound: snd, fill: fill}
	o.start(o.session)
	return o
}

func h264(s size, bitrate string, keySeconds int) []string {
	return []string{"-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-pix_fmt", "yuv420p",
		"-b:v", bitrate, "-maxrate", bitrate, "-bufsize", bitrate, "-g", fmt.Sprint(s.fps * keySeconds),
		"-c:a", "aac", "-b:a", "128k", "-ar", "44100"}
}

func obsArgs(s size, target string) []string {
	return append(h264(s, "10M", 1), "-f", "mpegts", target+"?pkt_size=1316")
}

// youtubeArgs follows YouTube's advice for 1080p: constant bitrate, a keyframe every
// 2 seconds, and more than its 5 Mbps minimum with room to spare on a modest upload.
func youtubeArgs(s size, address, key string) []string {
	return append(h264(s, "6M", 2), "-x264-params", "nal-hrd=cbr", "-f", "flv",
		strings.TrimSuffix(address, "/")+"/"+key)
}

func zoomArgs(device string) []string {
	return []string{"-map", "0:v", "-pix_fmt", "yuv420p", "-f", "v4l2", device,
		"-map", "1:a", "-f", "pulse", "-buffer_duration", "60", "-device", zoomSink, "PTZ camera"}
}

func (o *output) running() bool {
	o.timeMu.Lock()
	defer o.timeMu.Unlock()
	return time.Since(o.lastWrite) < 2*time.Second && o.error() == ""
}

func (o *output) session(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	fps := o.size.fps
	args := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error",
		"-probesize", "32", "-analyzeduration", "0", "-f", "rawvideo", "-pix_fmt", "yuv420p", "-s", fmt.Sprintf("%dx%d", o.size.w, o.size.h),
		"-framerate", fmt.Sprint(fps), "-i", "pipe:0",
		"-probesize", "32", "-analyzeduration", "0", "-f", "s16le", "-ar", fmt.Sprint(soundRate), "-ac", "2", "-i", "pipe:3"}, o.args...)
	// Stopping closes ffmpeg's inputs, so it can say goodbye to YouTube. It is killed if that takes too long.
	alive, kill := context.WithCancel(context.Background())
	defer kill()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(2*time.Second, kill) })()
	cmd := exec.CommandContext(alive, "ffmpeg", args...)
	cmd.Stderr = &errorLines{w: &o.worker, secret: o.secret}
	picture, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	soundRead, soundWrite, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.ExtraFiles = []*os.File{soundRead}
	err = cmd.Start()
	soundRead.Close()
	if err != nil {
		soundWrite.Close()
		return err
	}

	// Sound has its own goroutine, because ffmpeg may want it while a picture is still being written.
	sounds := make(chan []byte, 10*fps)
	go func() {
		defer soundWrite.Close()
		for data := range sounds {
			if _, err := soundWrite.Write(data); err != nil {
				cancel()
			}
		}
	}()

	// Each step sends one picture and exactly the sound that goes with it. If ffmpeg falls
	// behind, whole steps are skipped, so picture and sound can't slide apart.
	step := time.Second / time.Duration(fps)
	frame := make([]byte, o.size.frameBytes())
	samples := make([]stereo, soundRate/fps)
	hear := listener{sound: o.sound}
	started := time.Now()
	due := started
	for ctx.Err() == nil {
		o.fill(frame)
		hear.read(samples)
		data := make([]byte, 0, len(samples)*4)
		for _, v := range samples {
			data = append(data, byte(v[0]), byte(uint16(v[0])>>8), byte(v[1]), byte(uint16(v[1])>>8))
		}
		select {
		case sounds <- data:
		default:
			o.setError("This computer can't keep up with the video")
			cancel()
		}
		if _, err := picture.Write(frame); err != nil {
			break
		}
		now := time.Now()
		o.timeMu.Lock()
		o.lastWrite = now
		o.timeMu.Unlock()
		if now.Sub(started) > 3*time.Second {
			o.setError("")
		}
		if due = due.Add(step); now.Sub(due) > time.Second {
			due = now
		}
		time.Sleep(time.Until(due))
	}
	cancel()
	close(sounds)
	picture.Close()
	cmd.Wait()
	if parent.Err() == nil && o.error() == "" {
		return errors.New("The connection was lost. Trying again")
	}
	return nil
}

// black paints an empty picture.
func black(frame []byte, s size) {
	luma := s.w * s.h
	for i := range frame {
		if i < luma {
			frame[i] = 16
		} else {
			frame[i] = 128
		}
	}
}
