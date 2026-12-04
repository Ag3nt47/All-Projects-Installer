package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

//go:embed ui/*
var web embed.FS

type status struct {
	Stage    string `json:"stage"`
	Percent  int    `json:"percent"`
	Message  string `json:"message"`
	Download *int   `json:"download"`
	Install  *int   `json:"install"`
}

type state struct {
	Projects    []repo            `json:"projects"`
	Status      map[string]status `json:"status"`
	Root        string            `json:"root"`
	Platform    string            `json:"platform"`
	Discovering bool              `json:"discovering"`
	Busy        bool              `json:"busy"`
	Error       string            `json:"error"`
}

type dashboard struct {
	sync.Mutex
	state
	host   string
	token  string
	closed chan struct{}
}

func (d *dashboard) refresh() bool {
	d.Lock()
	if d.Busy || d.Discovering {
		d.Unlock()
		return false
	}
	d.Discovering, d.Error = true, ""
	d.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		projects, err := discover(ctx)
		d.Lock()
		defer d.Unlock()
		d.Discovering = false
		if err != nil {
			d.Error = err.Error()
			return
		}
		d.Projects = projects
	}()
	return true
}

func (d *dashboard) start() bool {
	d.Lock()
	if d.Busy || d.Discovering || len(d.Projects) == 0 {
		d.Unlock()
		return false
	}
	d.Busy = true
	d.Status = make(map[string]status, len(d.Projects))
	projects := d.Projects
	for _, p := range projects {
		d.Status[p.Name] = status{Stage: "Queued", Percent: 0, Message: "Waiting to start"}
	}
	d.Unlock()
	go func() {
		var workers sync.WaitGroup
		jobs := make(chan repo)
		for range 3 {
			workers.Go(func() {
				for p := range jobs {
					update := func(stage string, percent int, message string) {
						d.Lock()
						item := d.Status[p.Name]
						item.Stage, item.Percent, item.Message = stage, percent, message
						if stage == "Downloading" {
							item.Download = &percent
						}
						if stage == "Installing" {
							item.Install = &percent
						}
						if (stage == "Complete" || stage == "Files ready") && item.Install != nil {
							done := 100
							item.Install = &done
						}
						d.Status[p.Name] = item
						d.Unlock()
					}
					ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
					result, err := install(ctx, p, d.Root, update)
					cancel()
					if err != nil {
						update("Failed", -1, err.Error())
						continue
					}
					update(result.Stage, result.Percent, result.Message)
				}
			})
		}
		for _, p := range projects {
			jobs <- p
		}
		close(jobs)
		workers.Wait()
		d.Lock()
		d.Busy = false
		d.Unlock()
	}()
	return true
}

func openTarget(target string) error {
	switch runtime.GOOS {
	case "windows":
		if filepath.IsAbs(target) {
			return exec.Command("explorer.exe", target).Start()
		}
		return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", target).Start()
	case "darwin":
		return exec.Command("/usr/bin/open", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}

func (d *dashboard) handler(w http.ResponseWriter, r *http.Request) {
	if r.Host != d.host {
		http.Error(w, "Invalid host", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		if r.Header.Get("Origin") != "http://"+d.host || r.Header.Get("X-Installer-Token") != d.token {
			http.Error(w, "Invalid request", http.StatusForbidden)
			return
		}
		var accepted bool
		switch r.URL.Path {
		case "/api/install":
			accepted = d.start()
		case "/api/refresh":
			accepted = d.refresh()
		case "/api/folder":
			err := os.MkdirAll(d.Root, 0755)
			if err == nil {
				err = openTarget(d.Root)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			accepted = true
		case "/api/quit":
			d.Lock()
			if !d.Busy {
				select {
				case <-d.closed:
				default:
					close(d.closed)
				}
				accepted = true
			}
			d.Unlock()
		default:
			http.NotFound(w, r)
			return
		}
		if !accepted {
			http.Error(w, "Installer is busy or no projects are available", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch r.URL.Path {
	case "/api/state":
		d.Lock()
		defer d.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(d.state)
	case "/api/session":
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, d.token)
	case "/", "/app.js", "/style.css":
		name := r.URL.Path[1:]
		if name == "" {
			name = "index.html"
		}
		http.ServeFileFS(w, r, web, "ui/"+name)
	default:
		http.NotFound(w, r)
	}
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root := filepath.Join(home, "Ag3nt47 Projects")
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
			root = filepath.Join(local, "Ag3nt47", "Projects")
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	d := &dashboard{
		host: listener.Addr().String(), token: hex.EncodeToString(key), closed: make(chan struct{}),
		state: state{Projects: []repo{}, Status: map[string]status{}, Root: root, Platform: runtime.GOOS + "/" + runtime.GOARCH},
	}
	server := &http.Server{Handler: http.HandlerFunc(d.handler), ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	d.refresh()
	target := "http://" + d.host
	fmt.Println("Project Installer:", target)
	if err := openTarget(target); err != nil {
		log.Print("Open the installer address in your browser: ", err)
	}
	select {
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-d.closed:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return server.Shutdown(ctx)
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
