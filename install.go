package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type stageFunc func(stage string, percent int, message string)

type progressReader struct {
	io.Reader
	total, done int64
	last        int
	update      func(int)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	p.done += int64(n)
	if p.total > 0 {
		percent := min(100, int(100*p.done/p.total))
		if percent != p.last {
			p.last = percent
			p.update(percent)
		}
	}
	return n, err
}

func download(ctx context.Context, target, dest string, size int64, update stageFunc) (string, error) {
	resp, err := request(ctx, target)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("download returned %s", resp.Status)
	}
	if size <= 0 {
		size = resp.ContentLength
	}
	update("Downloading", -1, "Connecting to GitHub")
	f, err := os.Create(dest)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	reader := &progressReader{Reader: resp.Body, total: size, last: -1, update: func(p int) { update("Downloading", p, "Receiving files") }}
	n, copyErr := io.Copy(io.MultiWriter(f, hash), io.LimitReader(reader, (8<<30)+1))
	closeErr := f.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return "", err
	}
	if n > 8<<30 || (size > 0 && n != size) {
		return "", errors.New("download size did not match the expected size or exceeded the limit")
	}
	update("Downloading", 100, "Download complete")
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func releasedDigest(ctx context.Context, r repo, rel release, a asset) (string, error) {
	if a.Digest != "" {
		value, ok := strings.CutPrefix(a.Digest, "sha256:")
		decoded, err := hex.DecodeString(value)
		if !ok || err != nil || len(decoded) != sha256.Size {
			return "", errors.New("release has an invalid SHA-256 digest")
		}
		return strings.ToLower(value), nil
	}
	for _, candidate := range rel.Assets {
		if candidate.Name != a.Name+".sha256" || !approvedAssetURL(r, rel, candidate) {
			continue
		}
		resp, err := request(ctx, candidate.URL)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("checksum download returned %s", resp.Status)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if err != nil {
			return "", err
		}
		fields := strings.Fields(string(b))
		if len(fields) == 0 {
			break
		}
		decoded, err := hex.DecodeString(fields[0])
		if err != nil || len(decoded) != sha256.Size {
			return "", errors.New("release has an invalid SHA-256 checksum")
		}
		return strings.ToLower(fields[0]), nil
	}
	return "", nil
}

type archiveEntry struct {
	name string
	mode os.FileMode
	size int64
	link string
}

type extraction struct {
	root  string
	bytes int64
	links []archiveEntry
}

func unpackPath(root, name string) (string, error) {
	if strings.ContainsAny(name, "\\:") {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	rel, err := filepath.Localize(path.Clean(name))
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	return filepath.Join(root, rel), nil
}

func (x *extraction) add(e archiveEntry, r io.Reader) error {
	dest, err := unpackPath(x.root, e.name)
	if err != nil {
		return err
	}
	if e.mode.IsDir() {
		return os.MkdirAll(dest, 0755)
	}
	if e.mode.Type() == os.ModeSymlink {
		if path.IsAbs(e.link) || strings.ContainsAny(e.link, "\\:") {
			return fmt.Errorf("unsafe symlink %q", e.name)
		}
		if _, err := unpackPath(x.root, path.Join(path.Dir(e.name), e.link)); err != nil {
			return err
		}
		x.links = append(x.links, e)
		return nil
	}
	if !e.mode.IsRegular() {
		return fmt.Errorf("unsupported archive entry %q", e.name)
	}
	if e.size < 0 || e.size > (16<<30)-x.bytes {
		return errors.New("extracted files exceed the size limit")
	}
	x.bytes += e.size
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644|(e.mode.Perm()&0111))
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, e.size+1))
	err = errors.Join(err, f.Close())
	if err == nil && n != e.size {
		return fmt.Errorf("archive entry %q has the wrong size", e.name)
	}
	return err
}

func (x *extraction) finish() error {
	// Prepare every parent before creating links so archive entries cannot write through one.
	for _, e := range x.links {
		dest, err := unpackPath(x.root, e.name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			return err
		}
	}
	for _, e := range x.links {
		dest, _ := unpackPath(x.root, e.name)
		if err := os.Symlink(filepath.FromSlash(e.link), dest); err != nil {
			return err
		}
	}
	for _, e := range x.links {
		name, _ := unpackPath(x.root, e.name)
		resolved, err := filepath.EvalSymlinks(name)
		if err != nil {
			return fmt.Errorf("invalid archive symlink %q: %w", e.name, err)
		}
		rel, err := filepath.Rel(x.root, resolved)
		if err != nil || !filepath.IsLocal(rel) {
			return fmt.Errorf("archive symlink %q leaves the project folder", e.name)
		}
	}
	return nil
}

func unzip(src string, x *extraction, update stageFunc) error {
	z, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer z.Close()
	for i, f := range z.File {
		r, err := f.Open()
		if err != nil {
			return err
		}
		e := archiveEntry{name: f.Name, mode: f.Mode(), size: int64(f.UncompressedSize64)}
		if e.mode.Type() == os.ModeSymlink {
			b, readErr := io.ReadAll(io.LimitReader(r, 4097))
			if readErr != nil || len(b) > 4096 {
				r.Close()
				return errors.New("could not read archive symlink")
			}
			e.link = string(b)
		}
		err = errors.Join(x.add(e, r), r.Close())
		if err != nil {
			return err
		}
		update("Installing", 100*(i+1)/len(z.File), "Extracting files")
	}
	return x.finish()
}

func untar(src string, x *extraction, update stageFunc) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	p := &progressReader{Reader: f, total: info.Size(), last: -1, update: func(p int) { update("Installing", min(99, p), "Extracting files") }}
	g, err := gzip.NewReader(p)
	if err != nil {
		return err
	}
	defer g.Close()
	t := tar.NewReader(g)
	for {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := x.add(archiveEntry{name: h.Name, mode: h.FileInfo().Mode(), size: h.Size, link: h.Linkname}, t); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, g); err != nil {
		return err
	}
	return x.finish()
}

var nativeInstaller sync.Mutex

func installArtifact(ctx context.Context, a asset, rule recipe, src, dest, tmp string, verified bool, update stageFunc) error {
	x := &extraction{root: dest}
	switch strings.ToLower(filepath.Ext(a.Name)) {
	case ".zip":
		return unzip(src, x, update)
	case ".gz":
		return untar(src, x, update)
	case ".appimage":
		if err := os.Chmod(src, 0755); err != nil {
			return err
		}
		return os.Rename(src, filepath.Join(dest, a.Name))
	case ".exe":
		if runtime.GOOS != "windows" || !verified {
			return errors.New("verified Windows installer required")
		}
		nativeInstaller.Lock()
		defer nativeInstaller.Unlock()
		if err := exec.CommandContext(ctx, src, "/S").Run(); err != nil {
			return fmt.Errorf("Windows setup failed: %w", err)
		}
		return os.WriteFile(filepath.Join(dest, "Installed.txt"), []byte(a.Name+" completed Windows setup. Open the app from the Start menu.\n"), 0644)
	case ".dmg":
		if runtime.GOOS != "darwin" || !verified {
			return errors.New("verified macOS disk image required")
		}
		mount := filepath.Join(tmp, "mount")
		if err := os.Mkdir(mount, 0700); err != nil {
			return err
		}
		if err := exec.CommandContext(ctx, "/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, src).Run(); err != nil {
			return fmt.Errorf("mounting disk image: %w", err)
		}
		copyErr := exec.CommandContext(ctx, "/usr/bin/ditto", filepath.Join(mount, rule.App), filepath.Join(dest, rule.App)).Run()
		return errors.Join(copyErr, exec.Command("/usr/bin/hdiutil", "detach", mount).Run())
	}
	return errors.New("unsupported release format")
}

func install(ctx context.Context, r repo, root string, update stageFunc) (status, error) {
	update("Resolving", -1, "Checking GitHub for a matching release")
	a, rel, rule, err := selectAsset(ctx, r)
	source := errors.Is(err, errMissing)
	if err != nil && !source {
		return status{}, err
	}
	version := rel.Tag
	if source {
		version = "source"
	}
	if !repoName.MatchString(version) || version == "." || version == ".." {
		return status{}, errors.New("invalid release tag")
	}
	project, err := unpackPath(root, r.Name)
	if err != nil {
		return status{}, err
	}
	dest, err := unpackPath(project, version)
	if err != nil {
		return status{}, err
	}
	if err := os.MkdirAll(project, 0755); err != nil {
		return status{}, err
	}
	if _, err := os.Lstat(dest); err == nil {
		return finished(r, source, "Already present in "+dest), nil
	} else if !os.IsNotExist(err) {
		return status{}, err
	}
	tmp, err := os.MkdirTemp(project, ".install-")
	if err != nil {
		return status{}, err
	}
	defer os.RemoveAll(tmp)
	expected := ""
	if source {
		a = asset{Name: "source.tar.gz", URL: apiHost + "/repos/" + owner + "/" + r.Name + "/tarball"}
	} else {
		expected, err = releasedDigest(ctx, r, rel, a)
		if err != nil {
			return status{}, err
		}
	}
	src := filepath.Join(tmp, a.Name)
	actual, err := download(ctx, a.URL, src, a.Size, update)
	if err != nil {
		return status{}, err
	}
	update("Verifying", -1, "Checking downloaded files")
	if expected != "" && actual != expected {
		return status{}, errors.New("download failed SHA-256 verification")
	}
	update("Installing", -1, "Applying project files")
	payload := filepath.Join(tmp, "payload")
	if err := os.Mkdir(payload, 0755); err != nil {
		return status{}, err
	}
	if err := installArtifact(ctx, a, rule, src, payload, tmp, expected != "", update); err != nil {
		return status{}, err
	}
	if err := os.Rename(payload, dest); err != nil {
		return status{}, err
	}
	if source {
		return finished(r, source, "Source downloaded to "+dest), nil
	}
	if r.Mode == "Setup files" {
		return finished(r, source, "Setup files downloaded to "+dest), nil
	}
	if strings.EqualFold(filepath.Ext(a.Name), ".exe") {
		return finished(r, source, "Windows setup complete. Open the app from the Start menu."), nil
	}
	return finished(r, source, "Installed to "+dest), nil
}

func finished(r repo, source bool, message string) status {
	stage := "Complete"
	if source || r.Mode == "Setup files" {
		stage = "Files ready"
	}
	return status{Stage: stage, Percent: 100, Message: message}
}
