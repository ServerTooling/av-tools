// Command camera-control steers up to four PTZ cameras from a web page and
// sends the chosen one, with the mixer's sound, to YouTube, Zoom or OBS.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

func main() {
	log.SetFlags(0)
	folder, _ := os.UserConfigDir()
	listen := flag.String("listen", "127.0.0.1:8090", "address of the control page; use 0.0.0.0:8090 to allow tablets on the same network")
	settings := flag.String("config", filepath.Join(folder, "camera-control", "config.json"), "settings file")
	resolution := flag.String("size", "1920x1080", "picture size sent out")
	fps := flag.Int("fps", 30, "frames per second sent out")
	demo := flag.Bool("demo", false, "use four pretend cameras and leave your settings alone")
	open := flag.Bool("open", false, "open the control page; if the app is already running, only do that")
	flag.Parse()

	s := size{fps: *fps}
	if n, _ := fmt.Sscanf(*resolution, "%dx%d", &s.w, &s.h); n != 2 || s.w < 320 || s.h < 180 || s.w > 3840 || s.h > 2160 || s.w%2+s.h%2 != 0 || s.fps < 1 || s.fps > 60 {
		log.Fatal("-size must look like 1920x1080 and -fps must be from 1 to 60")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		log.Fatal("ffmpeg isn't installed. On Ubuntu or Debian: sudo apt install ffmpeg")
	}
	restart, err := run(*listen, *settings, s, *demo, *open)
	if err != nil {
		log.Fatal(err)
	}
	if restart { // into the version that was just installed; the page reloads by itself
		args := slices.DeleteFunc(slices.Clone(os.Args), func(a string) bool { return a == "-open" })
		log.Fatal(syscall.Exec(installedPath, args, os.Environ()))
	}
}

func run(listen, path string, s size, demo, open bool) (restart bool, err error) {
	page := pageAddress(listen)
	// Listen before touching any camera, in case another copy is already in charge of them.
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		if open && isRunning(page) {
			return false, openPage(page)
		}
		return false, err
	}
	defer listener.Close()
	c := defaultConfig()
	if demo {
		path = ""
		for i, name := range []string{"Wide", "Podium", "Band", "Side"} {
			cam, err := startSimCamera(i, 21259+i, 21300+i)
			if err != nil {
				return false, err
			}
			defer cam.close()
			cc := cam.config(name)
			c.Cameras[i] = &cc
		}
	} else if c, err = loadConfig(path); err != nil {
		return false, err
	}
	a := newApp(c, s, path)
	defer a.close() // stops any camera that is still moving

	updatesDone := make(chan struct{})
	defer close(updatesDone)
	go a.updates.watch(updatesDone)

	server := &http.Server{Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	log.Printf("Open %s in a browser", page)
	if open {
		if err := openPage(page); err != nil {
			log.Print("Couldn't open the browser: ", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-failed:
		return false, err
	case <-ctx.Done():
	case restart = <-a.quit:
	}
	// Let the browser hear that Quit worked.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	server.Shutdown(ctx)
	return restart, nil
}

func pageAddress(listen string) string {
	host, port, _ := net.SplitHostPort(listen)
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// isRunning tells this app apart from another program using the same port.
func isRunning(page string) bool {
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(page + "/api/status")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var status struct{ Cameras []any }
	return json.NewDecoder(resp.Body).Decode(&status) == nil && len(status.Cameras) == maxCameras
}

func openPage(page string) error {
	cmd := exec.Command("xdg-open", page)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
