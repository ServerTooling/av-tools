package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// version is set by the release build. A build without one never updates itself.
var version = ""

const (
	releasesURL   = "https://api.github.com/repos/ServerTooling/av-tools/releases?per_page=50"
	releasePrefix = "camera-control-v" // the repository releases other apps too
	installedPath = "/usr/bin/camera-control"
)

type release struct {
	version string
	url     string
	digest  string // "sha256:<hex>", worked out by GitHub when the file was uploaded
}

// updater finds, downloads and installs newer releases.
type updater struct {
	url     string
	version string
	install func(ctx context.Context, deb string) error

	mu      sync.Mutex
	found   *release
	working bool
	problem string
}

func newUpdater() *updater {
	return &updater{url: releasesURL, version: version, install: installDeb}
}

// watch checks at the start and then once a day.
func (u *updater) watch(done <-chan struct{}) {
	if path, _ := os.Executable(); u.version == "" || path != installedPath {
		return
	}
	for {
		u.check(context.Background()) // being offline isn't worth telling anyone about
		select {
		case <-done:
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

func (u *updater) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	body, err := get(ctx, u.url)
	if err != nil {
		return err
	}
	defer body.Close()
	var releases []struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 10<<20)).Decode(&releases); err != nil {
		return err
	}
	var best *release
	newest := u.version
	for _, r := range releases {
		v, ours := strings.CutPrefix(r.Tag, releasePrefix)
		if !ours || r.Draft || r.Prerelease || !newer(v, newest) {
			continue
		}
		for _, a := range r.Assets {
			if strings.HasSuffix(a.Name, "_amd64.deb") && a.Digest != "" {
				best, newest = &release{v, a.URL, a.Digest}, v
			}
		}
	}
	u.mu.Lock()
	u.found = best
	u.mu.Unlock()
	return nil
}

// newer compares versions such as 1.0.12 number by number.
func newer(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	if len(x) != 3 || len(y) != 3 {
		return false
	}
	for i := range x {
		m, err1 := strconv.Atoi(x[i])
		n, err2 := strconv.Atoi(y[i])
		if err1 != nil || err2 != nil {
			return false
		}
		if m != n {
			return m > n
		}
	}
	return false
}

func get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("Couldn't reach GitHub")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub answered with code %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (u *updater) begin() (*release, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.working || u.found == nil {
		return nil, errors.New("There is no update to install")
	}
	u.working, u.problem = true, ""
	return u.found, nil
}

func (u *updater) fail(err error) {
	u.mu.Lock()
	u.working, u.problem = false, err.Error()
	u.mu.Unlock()
}

func (u *updater) busy() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.working
}

type updateStatus struct {
	Version string `json:"version"` // running now
	Next    string `json:"next"`    // available, or empty
	Working bool   `json:"working"`
	Error   string `json:"error"`
}

func (u *updater) status() updateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := updateStatus{Version: u.version, Working: u.working, Error: u.problem}
	if u.found != nil {
		s.Next = u.found.version
	}
	return s
}

func (u *updater) apply(r *release) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "camera-control-update")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	deb := filepath.Join(dir, "camera-control.deb")
	if err := download(ctx, r, deb); err != nil {
		return err
	}
	return u.install(ctx, deb)
}

func download(ctx context.Context, r *release, path string) error {
	body, err := get(ctx, r.url)
	if err != nil {
		return err
	}
	defer body.Close()
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(file, sum), body); err != nil {
		return errors.New("The download stopped partway. Try again")
	}
	if "sha256:"+hex.EncodeToString(sum.Sum(nil)) != r.digest {
		return errors.New("The download was damaged, so it wasn't installed. Try again")
	}
	return file.Close()
}

// installDeb asks for the computer's password in a window, then installs.
func installDeb(ctx context.Context, deb string) error {
	out, err := exec.CommandContext(ctx, "pkexec", "/usr/bin/apt-get", "install", "-y", deb).CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &exit) && (exit.ExitCode() == 126 || exit.ExitCode() == 127):
		return errors.New("The update needs this computer's password. Nothing was changed")
	case errors.Is(err, exec.ErrNotFound):
		return errors.New("Updating needs pkexec: sudo apt install pkexec")
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return fmt.Errorf("Ubuntu couldn't install the update: %s", lines[len(lines)-1])
}

// startUpdate installs the update in the background, then asks for a restart.
func (a *app) startUpdate() error {
	a.editMu.Lock() // so that a stream can't start between the check and the update
	defer a.editMu.Unlock()
	a.mu.RLock()
	streaming := a.youtube != nil || a.zoom != nil
	a.mu.RUnlock()
	if streaming {
		return badRequest{errors.New("Stop YouTube and the Zoom camera before updating")}
	}
	r, err := a.updates.begin()
	if err != nil {
		return badRequest{err}
	}
	go func() {
		if err := a.updates.apply(r); err != nil {
			a.updates.fail(err)
			return
		}
		a.stop(true)
	}()
	return nil
}
