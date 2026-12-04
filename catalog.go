package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const owner = "Ag3nt47"
const apiHost = "https://api.github.com"

var client = &http.Client{Timeout: 30 * time.Minute}
var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

type repo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Branch      string `json:"default_branch"`
	Archived    bool   `json:"archived"`
	Mode        string `json:"mode"`
	Note        string `json:"note"`
}

type asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type release struct {
	Tag    string  `json:"tag_name"`
	Assets []asset `json:"assets"`
}

type recipe struct {
	Pattern string
	App     string
}

var recipes = map[string]map[string]recipe{
	"optimus": {
		"windows/amd64": {`^Optimus-Windows-x64\.zip$`, ""},
		"darwin/amd64":  {`^Optimus-macOS-x64\.zip$`, ""},
		"darwin/arm64":  {`^Optimus-macOS-arm64\.zip$`, ""},
		"linux/amd64":   {`^Optimus-Linux-x86_64\.tar\.gz$`, ""},
	},
	"angeronasuite": {
		"windows/amd64": {`^Angerona-v[0-9][\w.-]*-win64(?:-unsigned)?\.zip$`, ""},
		"darwin/arm64":  {`^Angerona-v[0-9][\w.-]*-macos-arm64\.zip$`, ""},
		"linux/amd64":   {`^Angerona-v[0-9][\w.-]*-linux-x86_64\.tar\.gz$`, ""},
	},
	"palamedes": {
		"windows/amd64": {`^Palamedes-Setup-[0-9][\w.-]*-x64\.exe$`, ""},
		"darwin/amd64":  {`^Palamedes-[0-9][\w.-]*-mac-universal\.dmg$`, "Palamedes.app"},
		"darwin/arm64":  {`^Palamedes-[0-9][\w.-]*-mac-universal\.dmg$`, "Palamedes.app"},
		"linux/amd64":   {`^Palamedes-[0-9][\w.-]*-linux-x86_64\.AppImage$`, ""},
	},
	"consilium-ai": {
		"windows/amd64": {`^Consilium-Windows-Setup\.exe$`, ""},
		"darwin/amd64":  {`^Consilium-macOS\.dmg$`, "Consilium.app"},
		"darwin/arm64":  {`^Consilium-macOS\.dmg$`, "Consilium.app"},
		"linux/amd64":   {`^Consilium-Linux-x86_64\.AppImage$`, ""},
	},
	"jarvis-local": {
		"windows/amd64": {`^JARVIS-v[0-9][\w.-]*-win64\.zip$`, ""},
	},
	"daedalus-a.i.-engineering-suite": {
		"windows/amd64": {`^Daedalus-AI-Suite-Windows\.zip$`, ""},
	},
}

func platformRecipe(r repo) recipe {
	return recipes[strings.ToLower(r.Name)][runtime.GOOS+"/"+runtime.GOARCH]
}

func describe(r *repo) {
	r.Mode, r.Note = "Source", "Downloads the repository files. See its README for setup."
	if platformRecipe(*r).Pattern != "" {
		r.Mode, r.Note = "Desktop release", "Installs the matching GitHub release when available."
	}
	switch strings.ToLower(r.Name) {
	case "optimus-macos-support", "angerona-macos-support":
		r.Mode, r.Note = "Add-on", "Downloads the files. Enable this add-on through its parent app on macOS."
	case "ui-design-bundle":
		r.Mode, r.Note = "Design assets", "Downloads the UI components, references, and documentation."
	case "daedalus-a.i.-engineering-suite":
		if r.Mode == "Desktop release" {
			r.Mode, r.Note = "Setup files", "Downloads the Windows setup files. Run Install-Daedalus.bat in the project folder."
		}
	}
}

func request(ctx context.Context, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Ag3nt47-Project-Installer")
	return client.Do(req)
}

var errMissing = errors.New("GitHub item not found")

func github(ctx context.Context, path string, out any) error {
	resp, err := request(ctx, apiHost+path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return errMissing
	}
	if resp.StatusCode == 429 || (resp.StatusCode == 403 && resp.Header.Get("X-RateLimit-Remaining") == "0") {
		return errors.New("GitHub API rate limit reached. Try again after GitHub resets the limit")
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("GitHub API returned %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

func discover(ctx context.Context) ([]repo, error) {
	all := []repo{}
	for page := 1; ; page++ {
		batch := []repo{}
		err := github(ctx, fmt.Sprintf("/users/%s/repos?type=owner&sort=full_name&per_page=100&page=%d", owner, page), &batch)
		if err != nil {
			return nil, err
		}
		for _, r := range batch {
			if repoName.MatchString(r.Name) && r.Name != "." && r.Name != ".." {
				describe(&r)
				all = append(all, r)
			}
		}
		if len(batch) < 100 {
			return all, nil
		}
	}
}

func selectAsset(ctx context.Context, r repo) (asset, release, recipe, error) {
	rule := platformRecipe(r)
	if rule.Pattern == "" {
		return asset{}, release{}, rule, errMissing
	}
	var rel release
	err := github(ctx, "/repos/"+owner+"/"+r.Name+"/releases/latest", &rel)
	if err != nil {
		return asset{}, rel, rule, err
	}
	pattern := regexp.MustCompile(rule.Pattern)
	for _, a := range rel.Assets {
		if pattern.MatchString(a.Name) && approvedAssetURL(r, rel, a) {
			return a, rel, rule, nil
		}
	}
	return asset{}, rel, rule, errMissing
}

func approvedAssetURL(r repo, rel release, a asset) bool {
	u, err := url.Parse(a.URL)
	return err == nil && u.Scheme == "https" && u.Host == "github.com" && u.User == nil &&
		u.Path == "/"+owner+"/"+r.Name+"/releases/download/"+rel.Tag+"/"+a.Name &&
		u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(a.Name, "/\\")
}
