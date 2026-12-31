package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"sync"
	"time"
)

// protocol is one of the ways cameras carry VISCA over a network.
type protocol struct {
	network string
	sony    bool // wraps each command in Sony's 8-byte header
	port    int
}

var protocols = map[string]protocol{
	"visca-tcp":  {"tcp", false, 5678},
	"visca-udp":  {"udp", false, 1259},
	"visca-sony": {"udp", true, 52381},
}

const (
	panMax, tiltMax, zoomMax = 0x18, 0x14, 7
	zoomFull                 = 0x4000 // end of the optical range on most VISCA cameras
	replyTimeout             = 250 * time.Millisecond
	motionTimeout            = 1200 * time.Millisecond // stop if the browser goes quiet this long
)

func speedByte(v float64, top int) byte {
	return byte(max(1, math.Round(math.Abs(v)*float64(top))))
}

// driveCmd takes speeds from -1 to 1. Right and up are positive.
func driveCmd(pan, tilt float64) []byte {
	h, v := byte(3), byte(3)
	if pan > 0 {
		h = 2
	} else if pan < 0 {
		h = 1
	}
	if tilt > 0 {
		v = 1
	} else if tilt < 0 {
		v = 2
	}
	return []byte{0x81, 1, 6, 1, speedByte(pan, panMax), speedByte(tilt, tiltMax), h, v, 0xFF}
}

// zoomCmd takes a speed from -1 (wider) to 1 (tighter).
func zoomCmd(speed float64) []byte {
	code := byte(math.Round(math.Abs(speed) * zoomMax))
	switch {
	case speed > 0:
		code |= 0x20
	case speed < 0:
		code |= 0x30
	default:
		code = 0
	}
	return []byte{0x81, 1, 4, 7, code, 0xFF}
}

// zoomToCmd takes a level from 0 (widest) to 1 (full optical zoom).
func zoomToCmd(level float64) []byte {
	n := int(math.Round(level * zoomFull))
	return []byte{0x81, 1, 4, 0x47, byte(n >> 12 & 15), byte(n >> 8 & 15), byte(n >> 4 & 15), byte(n & 15), 0xFF}
}

func presetCmd(number int, save bool) []byte {
	action := byte(2)
	if save {
		action = 1
	}
	return []byte{0x81, 1, 4, 0x3F, action, byte(number), 0xFF}
}

var (
	homeCmd      = []byte{0x81, 1, 6, 4, 0xFF}
	autofocusCmd = []byte{0x81, 1, 4, 0x38, 2, 0xFF}
	zoomInquiry  = []byte{0x81, 9, 4, 0x47, 0xFF}
)

// link is one camera's control connection. Commands go out one at a time.
type link struct {
	proto protocol
	addr  string

	mu       sync.Mutex
	conn     net.Conn
	sequence uint32
}

func newLink(host, protoName string, port int) *link {
	p := protocols[protoName]
	if port == 0 {
		port = p.port
	}
	return &link{proto: p, addr: net.JoinHostPort(host, strconv.Itoa(port))}
}

func (l *link) drop() {
	if l.conn != nil {
		l.conn.Close()
		l.conn = nil
	}
}

func (l *link) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.drop()
}

func (l *link) open() error {
	conn, err := net.DialTimeout(l.proto.network, l.addr, 1500*time.Millisecond)
	if err != nil {
		return err
	}
	l.conn = conn
	if l.proto.sony { // start the camera's sequence count over
		l.sequence = 0
		if _, err := conn.Write([]byte{2, 0, 0, 1, 0, 0, 0, 0, 1}); err != nil {
			return err
		}
		conn.SetReadDeadline(time.Now().Add(replyTimeout))
		conn.Read(make([]byte, 64)) // some cameras don't answer this one
	}
	return nil
}

// discardOldReplies clears late answers, so they aren't taken for the next command's.
func (l *link) discardOldReplies() error {
	buf := make([]byte, 1024)
	for {
		l.conn.SetReadDeadline(time.Now().Add(time.Millisecond))
		if _, err := l.conn.Read(buf); errors.Is(err, os.ErrDeadlineExceeded) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// exchange sends once. The reply is nil if the camera stays silent.
func (l *link) exchange(cmd []byte, inquiry bool) ([]byte, error) {
	if l.conn == nil {
		if err := l.open(); err != nil {
			return nil, err
		}
	}
	if err := l.discardOldReplies(); err != nil {
		return nil, err
	}
	if l.proto.sony {
		l.sequence++
		kind := uint16(0x0100)
		if inquiry {
			kind = 0x0110
		}
		header := binary.BigEndian.AppendUint16(nil, kind)
		header = binary.BigEndian.AppendUint16(header, uint16(len(cmd)))
		header = binary.BigEndian.AppendUint32(header, l.sequence)
		cmd = append(header, cmd...)
	}
	l.conn.SetDeadline(time.Now().Add(replyTimeout))
	if _, err := l.conn.Write(cmd); err != nil {
		return nil, err
	}
	var pending []byte
	buf := make([]byte, 1024)
	for {
		n, err := l.conn.Read(buf)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		data := buf[:n]
		if l.proto.sony {
			data = data[min(8, n):]
		}
		pending = append(pending, data...)
		for {
			end := bytes.IndexByte(pending, 0xFF)
			if end < 0 {
				break
			}
			msg := pending[:end+1]
			pending = pending[end+1:]
			if len(msg) < 3 {
				continue
			}
			kind := msg[1] >> 4
			// An inquiry's answer carries data. A bare "completed" is from an older command.
			if kind == 6 || (inquiry && kind == 5 && len(msg) > 3) || (!inquiry && (kind == 4 || kind == 5)) {
				return msg, nil
			}
		}
	}
}

// send tries twice, because a lost "stop" would leave the camera moving.
// Every command in this file is safe to repeat.
func (l *link) send(cmd []byte, inquiry bool) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var failure error
	for range 2 {
		reply, err := l.exchange(cmd, inquiry)
		if err != nil {
			failure = err
			l.drop()
			continue
		}
		if reply == nil {
			continue
		}
		if reply[1]>>4 == 6 {
			return nil, errors.New("The camera refused that command")
		}
		return reply, nil
	}
	if failure != nil {
		return nil, fmt.Errorf("Can't reach the camera's controls at %s", l.addr)
	}
	return nil, errors.New("The camera didn't confirm the command. Check its control type and port in Settings")
}

func (l *link) zoomLevel() (float64, error) {
	r, err := l.send(zoomInquiry, true)
	if err != nil {
		return 0, err
	}
	if len(r) != 7 {
		return 0, errors.New("The camera didn't report its zoom level")
	}
	n := int(r[2]&15)<<12 | int(r[3]&15)<<8 | int(r[4]&15)<<4 | int(r[5]&15)
	return min(1, float64(n)/zoomFull), nil
}

// motion is how fast the camera is moving, each from -1 to 1.
type motion struct {
	Pan  float64 `json:"pan"`
	Tilt float64 `json:"tilt"`
	Zoom float64 `json:"zoom"`
}

// mover is hold-to-move, with a safety stop if the browser disappears.
type mover struct {
	link *link
	done chan struct{}

	mu       sync.Mutex
	current  motion
	deadline time.Time
}

func newMover(l *link) *mover {
	m := &mover{link: l, done: make(chan struct{})}
	go m.watch()
	return m
}

func (m *mover) move(want motion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.apply(want)
}

func (m *mover) apply(want motion) error {
	// Record the move before sending it, so a move whose reply got lost still gets stopped.
	previous := m.current
	m.current = want
	m.deadline = time.Now().Add(motionTimeout)
	stopping := want == motion{}
	var failure error
	if stopping || want.Pan != previous.Pan || want.Tilt != previous.Tilt {
		if _, err := m.link.send(driveCmd(want.Pan, want.Tilt), false); err != nil {
			failure = err
		}
	}
	if stopping || want.Zoom != previous.Zoom {
		if _, err := m.link.send(zoomCmd(want.Zoom), false); err != nil {
			failure = err
		}
	}
	return failure
}

func (m *mover) watch() {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-m.done:
			return
		case <-tick.C:
			m.mu.Lock()
			if m.current != (motion{}) && time.Now().After(m.deadline) {
				m.apply(motion{})
			}
			m.mu.Unlock()
		}
	}
}

func (m *mover) close() {
	close(m.done)
	m.mu.Lock()
	if m.current != (motion{}) {
		m.apply(motion{})
	}
	m.mu.Unlock()
	m.link.close()
}
