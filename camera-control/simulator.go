package main

import (
	"fmt"
	"math"
	"net"
	"os/exec"
	"sync"
	"time"
)

// Four pretend PTZ cameras, for trying the app and for the tests. Each one answers
// VISCA over UDP and streams a drawn stage that really pans, tilts and zooms.

const (
	worldW, worldH = 2560, 1440
	simW, simH     = 1280, 720
)

type yuv [3]byte

var simWalls = []yuv{{70, 140, 118}, {74, 136, 134}, {78, 124, 118}, {90, 114, 138}}

type position struct{ x, y, zoom float64 } // x and y from 0 to 1; zoom 0 is wide

type simCamera struct {
	control   *net.UDPConn
	videoPort int
	encoder   *exec.Cmd
	world     []yuv
	done      chan struct{}

	mu      sync.Mutex
	at      position
	moving  motion
	presets map[byte]position
	silent  bool // tests: stop answering
}

func startSimCamera(index, controlPort, videoPort int) (*simCamera, error) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: controlPort})
	if err != nil {
		return nil, err
	}
	s := &simCamera{control: conn, videoPort: videoPort, world: drawWorld(simWalls[index%4]),
		done: make(chan struct{}), at: position{0.5, 0.5, 0}, presets: map[byte]position{}}
	s.encoder = exec.Command("ffmpeg", "-loglevel", "quiet", "-f", "rawvideo", "-pix_fmt", "yuv420p",
		"-s", fmt.Sprintf("%dx%d", simW, simH), "-r", "30", "-i", "pipe:0",
		"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-g", "15",
		"-f", "mpegts", fmt.Sprintf("udp://127.0.0.1:%d?pkt_size=1316", videoPort))
	in, err := s.encoder.StdinPipe()
	if err == nil {
		err = s.encoder.Start()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	go s.listen()
	go func() {
		tick := time.NewTicker(time.Second / 30)
		defer tick.Stop()
		frame := make([]byte, simW*simH*3/2)
		for n := 0; ; n++ {
			select {
			case <-s.done:
				return
			case <-tick.C:
				s.render(frame, s.step(1.0/30), n)
				if _, err := in.Write(frame); err != nil {
					return
				}
			}
		}
	}()
	return s, nil
}

func (s *simCamera) config(name string) cameraConfig {
	return cameraConfig{Name: name, Host: "127.0.0.1", Protocol: "visca-udp",
		Port: s.control.LocalAddr().(*net.UDPAddr).Port, URL: fmt.Sprintf("udp://127.0.0.1:%d", s.videoPort)}
}

func (s *simCamera) close() {
	close(s.done)
	s.control.Close()
	s.encoder.Process.Kill()
	s.encoder.Wait()
}

func (s *simCamera) position() position {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.at
}

func (s *simCamera) motion() motion {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.moving
}

func (s *simCamera) setSilent(v bool) {
	s.mu.Lock()
	s.silent = v
	s.mu.Unlock()
}

func (s *simCamera) listen() {
	buf := make([]byte, 64)
	for {
		n, from, err := s.control.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 5 {
			continue
		}
		s.mu.Lock()
		reply, silent := s.handle(buf[:n]), s.silent
		s.mu.Unlock()
		if !silent {
			s.control.WriteToUDP(reply, from)
		}
	}
}

func (s *simCamera) handle(p []byte) []byte {
	sign := func(b, plus, minus byte) float64 {
		switch b {
		case plus:
			return 1
		case minus:
			return -1
		}
		return 0
	}
	switch {
	case p[1] == 9 && p[3] == 0x47:
		n := int(math.Round(s.at.zoom * zoomFull))
		return []byte{0x90, 0x50, byte(n >> 12 & 15), byte(n >> 8 & 15), byte(n >> 4 & 15), byte(n & 15), 0xFF}
	case p[2] == 6 && p[3] == 1 && len(p) == 9:
		s.moving.Pan = sign(p[6], 2, 1) * float64(p[4]) / panMax
		s.moving.Tilt = sign(p[7], 1, 2) * float64(p[5]) / tiltMax
	case p[2] == 6 && p[3] == 4:
		s.at = position{0.5, 0.5, 0}
	case p[2] == 4 && p[3] == 7:
		s.moving.Zoom = sign(p[4]>>4, 2, 3) * float64(p[4]&15+1) / 8
	case p[2] == 4 && p[3] == 0x47 && len(p) == 9:
		s.at.zoom = float64(int(p[4])<<12|int(p[5])<<8|int(p[6])<<4|int(p[7])) / zoomFull
	case p[2] == 4 && p[3] == 0x3F && len(p) == 7:
		if p[4] == 1 {
			s.presets[p[5]] = s.at
		} else if saved, ok := s.presets[p[5]]; ok {
			s.at = saved
		}
	case p[2] == 4 && p[3] == 0x38: // autofocus: nothing to show
	default:
		return []byte{0x90, 0x60, 2, 0xFF}
	}
	return []byte{0x90, 0x41, 0xFF}
}

func (s *simCamera) step(seconds float64) position {
	s.mu.Lock()
	defer s.mu.Unlock()
	clamp := func(v float64) float64 { return min(1, max(0, v)) }
	reach := seconds * 0.5 * (1 - 0.7*s.at.zoom)
	s.at.zoom = clamp(s.at.zoom + s.moving.Zoom*seconds*0.4)
	s.at.x = clamp(s.at.x + s.moving.Pan*reach)
	s.at.y = clamp(s.at.y - s.moving.Tilt*reach)
	return s.at
}

// render draws what the camera sees, plus a moving mark that shows the picture is live.
func (s *simCamera) render(frame []byte, at position, n int) {
	view := 1920 * (1 - 0.75*at.zoom)
	scale := view / simW
	left := (worldW - view) * at.x
	top := (worldH - view*9/16) * at.y
	luma := simW * simH
	cols := make([]int, simW)
	for x := range cols {
		cols[x] = int(left + float64(x)*scale)
	}
	for y := range simH {
		row := s.world[int(top+float64(y)*scale)*worldW:]
		for x, c := range cols {
			frame[y*simW+x] = row[c][0]
		}
		if y%2 == 0 {
			at := y / 2 * simW / 2
			for x := 0; x < simW; x += 2 {
				frame[luma+at+x/2] = row[cols[x]][1]
				frame[luma*5/4+at+x/2] = row[cols[x]][2]
			}
		}
	}
	mark := n * 6 % (simW - 40)
	for y := simH - 14; y < simH-6; y++ {
		for x := mark; x < mark+40; x++ {
			frame[y*simW+x] = 230
		}
	}
}

func drawWorld(wall yuv) []yuv {
	world := make([]yuv, worldW*worldH)
	box := func(x, y, w, h int, c yuv) {
		for row := y; row < y+h; row++ {
			for col := x; col < x+w; col++ {
				world[row*worldW+col] = c
			}
		}
	}
	disc := func(cx, cy, r int, c yuv) {
		for y := -r; y <= r; y++ {
			for x := -r; x <= r; x++ {
				if x*x+y*y <= r*r {
					world[(cy+y)*worldW+cx+x] = c
				}
			}
		}
	}
	cream, wood, skin := yuv{205, 112, 138}, yuv{105, 104, 150}, yuv{165, 108, 152}
	box(0, 0, worldW, worldH, wall)
	box(0, 1040, worldW, 400, yuv{75, 112, 145}) // platform
	box(1080, 170, 400, 260, cream)              // projection screen
	for i := range 3 {                           // windows
		box(1760+i*230, 280, 120, 430, yuv{190, 142, 112})
	}
	for i := range 5 { // band
		box(250+i*140, 890, 90, 190, yuv{85, 116, 185})
		disc(295+i*140, 850, 38, skin)
	}
	box(1225, 760, 110, 200, yuv{40, 132, 126}) // speaker
	disc(1280, 710, 45, skin)
	box(1190, 880, 180, 240, wood) // podium
	return world
}
