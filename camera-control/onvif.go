package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Finding cameras and their video address with ONVIF, which nearly all network cameras speak.

const discoveryAddress = "239.255.255.250:3702"

type foundCamera struct {
	Name    string `json:"name"`
	Host    string `json:"host"`
	Address string `json:"address"` // where the camera answers ONVIF requests
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// discover asks every network this computer is plugged into for cameras.
func discover(ctx context.Context) []foundCamera {
	var mu sync.Mutex
	var wait sync.WaitGroup
	found := map[string]foundCamera{}
	interfaces, _ := net.Interfaces()
	for _, i := range interfaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagMulticast == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, _ := i.Addrs()
		for _, a := range addresses {
			ip, ok := a.(*net.IPNet)
			if !ok || ip.IP.To4() == nil {
				continue
			}
			wait.Add(1)
			go func() {
				defer wait.Done()
				for _, c := range probe(ctx, ip.IP.String()+":0", discoveryAddress) {
					mu.Lock()
					found[c.Host] = c
					mu.Unlock()
				}
			}()
		}
	}
	wait.Wait()
	list := []foundCamera{}
	for _, c := range found {
		list = append(list, c)
	}
	slices.SortFunc(list, func(a, b foundCamera) int { return strings.Compare(a.Host, b.Host) })
	return list
}

func probe(ctx context.Context, from, to string) []foundCamera {
	conn, err := net.ListenPacket("udp4", from)
	if err != nil {
		return nil
	}
	defer conn.Close()
	target, err := net.ResolveUDPAddr("udp4", to)
	if err != nil {
		return nil
	}
	id := randomBytes(16)
	message := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+
		`<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope" xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery" xmlns:dn="http://www.onvif.org/ver10/network/wsdl">`+
		`<e:Header><w:MessageID>uuid:%x-%x-%x-%x-%x</w:MessageID><w:To>urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To><w:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action></e:Header>`+
		`<e:Body><d:Probe><d:Types>dn:NetworkVideoTransmitter</d:Types></d:Probe></e:Body></e:Envelope>`,
		id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	var cameras []foundCamera
	buf := make([]byte, 1<<16)
	for range 2 { // ask twice, because these messages can get lost
		conn.WriteTo([]byte(message), target)
		conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		for ctx.Err() == nil {
			n, sender, err := conn.ReadFrom(buf)
			if err != nil {
				break
			}
			if c, ok := parseProbeMatch(buf[:n], sender.(*net.UDPAddr).IP.String()); ok {
				cameras = append(cameras, c)
			}
		}
	}
	return cameras
}

func decodeXML(data []byte, into any) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d.Decode(into)
}

func parseProbeMatch(data []byte, sender string) (foundCamera, bool) {
	var reply struct {
		Matches []struct {
			Scopes string
			XAddrs string
		} `xml:"Body>ProbeMatches>ProbeMatch"`
	}
	if decodeXML(data, &reply) != nil {
		return foundCamera{}, false
	}
	for _, m := range reply.Matches {
		for _, address := range strings.Fields(m.XAddrs) {
			address, err := atHost(address, sender)
			if err != nil {
				continue
			}
			c := foundCamera{Name: "Camera", Host: sender, Address: address}
			for _, scope := range strings.Fields(m.Scopes) {
				if _, name, ok := strings.Cut(scope, "onvif.org/name/"); ok {
					if name, err := url.PathUnescape(name); err == nil && name != "" {
						c.Name = name
					}
				}
			}
			return c, true
		}
	}
	return foundCamera{}, false
}

// atHost keeps an address's port and path but points it at the camera we are talking to.
// Cameras often report an old address, and it stops a reply from sending us elsewhere.
func atHost(address, host string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || (u.Scheme != "http" && u.Scheme != "rtsp") {
		return "", errors.New("unusable address")
	}
	if port := u.Port(); port != "" {
		host = net.JoinHostPort(host, port)
	}
	u.Host, u.User = host, nil
	return u.String(), nil
}

type onvifClient struct {
	username, password string
	clockOffset        time.Duration // cameras refuse logins whose time differs from their own clock
	http               http.Client
}

var errLogin = errors.New("The camera refused that username or password")

func escapeXML(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (o *onvifClient) security() string {
	nonce := randomBytes(16)
	created := time.Now().Add(o.clockOffset).UTC().Format("2006-01-02T15:04:05.000Z")
	digest := sha1.Sum(slices.Concat(nonce, []byte(created), []byte(o.password)))
	const ns = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-"
	return fmt.Sprintf(`<s:Header><Security s:mustUnderstand="1" xmlns="%swssecurity-secext-1.0.xsd"><UsernameToken>`+
		`<Username>%s</Username><Password Type="%susername-token-profile-1.0#PasswordDigest">%s</Password>`+
		`<Nonce EncodingType="%ssoap-message-security-1.0#Base64Binary">%s</Nonce>`+
		`<Created xmlns="%swssecurity-utility-1.0.xsd">%s</Created></UsernameToken></Security></s:Header>`,
		ns, escapeXML(o.username), ns, base64.StdEncoding.EncodeToString(digest[:]),
		ns, base64.StdEncoding.EncodeToString(nonce), ns, created)
}

func (o *onvifClient) call(ctx context.Context, address, body string, login bool, into any) error {
	header := ""
	if login && o.username != "" {
		header = o.security()
	}
	envelope := `<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope">` +
		header + `<s:Body>` + body + `</s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, "POST", address, strings.NewReader(envelope))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/soap+xml; charset=utf-8")
	resp, err := o.http.Do(req)
	if err != nil {
		return errors.New("The camera didn't answer. Check that it's switched on and on this network")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusUnauthorized || bytes.Contains(data, []byte("NotAuthorized")) ||
		bytes.Contains(data, []byte("FailedAuthentication")) {
		return errLogin
	}
	if resp.StatusCode != http.StatusOK || decodeXML(data, into) != nil {
		return fmt.Errorf("The camera gave an answer this app can't use (code %d). Enter its details by hand", resp.StatusCode)
	}
	return nil
}

type videoProfile struct {
	Token    string `xml:"token,attr"`
	Encoding string `xml:"VideoEncoderConfiguration>Encoding"`
	Width    int    `xml:"VideoEncoderConfiguration>Resolution>Width"`
}

// bestProfile prefers H.264 up to 1080p: that is what OBS gets, and 4K or H.265 costs
// this computer a lot more work.
func bestProfile(profiles []videoProfile) videoProfile {
	score := func(p videoProfile) int {
		s := p.Width
		if p.Width > 1920 {
			s = 1000 - p.Width/100
		}
		if p.Encoding == "H264" {
			s += 10000
		}
		return s
	}
	return slices.MaxFunc(profiles, func(a, b videoProfile) int { return score(a) - score(b) })
}

// videoAddress signs in to a camera and asks where its video is.
func videoAddress(ctx context.Context, device, username, password string) (string, error) {
	u, err := url.Parse(device)
	if err != nil || u.Scheme != "http" || !hostPattern.MatchString(u.Hostname()) {
		return "", badRequest{errors.New("That isn't a camera address")}
	}
	host := u.Hostname()
	o := &onvifClient{username: username, password: password}
	o.http.Timeout = 5 * time.Second
	o.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	var clock struct {
		T struct {
			Time struct{ Hour, Minute, Second int }
			Date struct{ Year, Month, Day int }
		} `xml:"Body>GetSystemDateAndTimeResponse>SystemDateAndTime>UTCDateTime"`
	}
	const deviceNS, mediaNS = "http://www.onvif.org/ver10/device/wsdl", "http://www.onvif.org/ver10/media/wsdl"
	// A camera that won't tell the time may still accept ours.
	if o.call(ctx, device, `<GetSystemDateAndTime xmlns="`+deviceNS+`"/>`, false, &clock) == nil && clock.T.Date.Year > 0 {
		t := clock.T
		o.clockOffset = time.Until(time.Date(t.Date.Year, time.Month(t.Date.Month), t.Date.Day,
			t.Time.Hour, t.Time.Minute, t.Time.Second, 0, time.UTC))
	}

	var services struct {
		Media string `xml:"Body>GetCapabilitiesResponse>Capabilities>Media>XAddr"`
	}
	if err := o.call(ctx, device, `<GetCapabilities xmlns="`+deviceNS+`"><Category>All</Category></GetCapabilities>`, true, &services); err != nil {
		return "", err
	}
	media, err := atHost(services.Media, host)
	if err != nil {
		return "", errors.New("The camera didn't say where its video is. Enter its details by hand")
	}
	var profiles struct {
		List []videoProfile `xml:"Body>GetProfilesResponse>Profiles"`
	}
	if err := o.call(ctx, media, `<GetProfiles xmlns="`+mediaNS+`"/>`, true, &profiles); err != nil {
		return "", err
	}
	if len(profiles.List) == 0 {
		return "", errors.New("The camera has no video streams set up. Check its own settings page")
	}
	var stream struct {
		URI string `xml:"Body>GetStreamUriResponse>MediaUri>Uri"`
	}
	request := fmt.Sprintf(`<GetStreamUri xmlns="%s"><StreamSetup><Stream xmlns="http://www.onvif.org/ver10/schema">RTP-Unicast</Stream>`+
		`<Transport xmlns="http://www.onvif.org/ver10/schema"><Protocol>RTSP</Protocol></Transport></StreamSetup>`+
		`<ProfileToken>%s</ProfileToken></GetStreamUri>`, mediaNS, escapeXML(bestProfile(profiles.List).Token))
	if err := o.call(ctx, media, request, true, &stream); err != nil {
		return "", err
	}
	video, err := atHost(stream.URI, host)
	if err != nil || !strings.HasPrefix(video, "rtsp:") {
		return "", errors.New("The camera didn't give a video address. Enter it by hand")
	}
	return video, nil
}

// detectControl tries each way of carrying VISCA. It returns "" if none gets an answer.
func detectControl(host string) string {
	order := []string{"visca-tcp", "visca-udp", "visca-sony"}
	answered := make([]bool, len(order))
	var wait sync.WaitGroup
	for i, name := range order {
		wait.Add(1)
		go func() {
			defer wait.Done()
			l := newLink(host, name, 0)
			defer l.close()
			_, err := l.zoomLevel() // a question, so the camera doesn't move
			answered[i] = err == nil
		}()
	}
	wait.Wait()
	if i := slices.Index(answered, true); i >= 0 {
		return order[i]
	}
	return ""
}
