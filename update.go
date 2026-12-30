package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Both are set by the build on GitHub (-ldflags -X). Without a version, Attic was built by hand and leaves itself alone.
var (
	version string
	github  = "https://api.github.com/repos/qjao/attic"
)

// Update is what the page has to know about newer versions.
type Update struct {
	Newer  string `json:"newer,omitempty"`  // the version that is ready
	Locked bool   `json:"locked,omitempty"` // GitHub shows the versions only with a key
	Busy   bool   `json:"busy,omitempty"`
}

type release struct {
	Tag    string `json:"tag_name"`
	Assets []struct{ Name, URL, Digest string }
}

var errGitHubKey = errors.New("GitHub does not show the versions of Attic with this key")

func githubGet(key, url, accept string, wait time.Duration) ([]byte, error) {
	q, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	q.Header.Set("User-Agent", "Attic")
	q.Header.Set("Accept", accept)
	if key != "" {
		q.Header.Set("Authorization", "Bearer "+key) // Go drops it when GitHub sends the download to another host
	}
	r, err := (&http.Client{Timeout: wait}).Do(q)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	switch r.StatusCode {
	case 200:
		return io.ReadAll(io.LimitReader(r.Body, 200<<20))
	case 401, 404: // a private repository says 404 to strangers
		return nil, errGitHubKey
	}
	return nil, fmt.Errorf("GitHub answered %s", r.Status)
}

func latest(key string) (r release, err error) {
	b, err := githubGet(key, github+"/releases/latest", "application/vnd.github+json", 20*time.Second)
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

func (l *Library) lookForUpdate() error {
	if version == "" {
		return nil
	}
	r, err := latest(l.key("github"))
	l.mu.Lock()
	defer l.mu.Unlock()
	l.update.Newer, l.update.Locked = "", errors.Is(err, errGitHubKey)
	if n := strings.TrimPrefix(r.Tag, "v"); err == nil && versionLess(version, n) {
		l.update.Newer = n
	}
	return err
}

// newProgram gets the program for this system out of the newest release.
func newProgram(key string) ([]byte, error) {
	r, err := latest(key)
	if err != nil {
		return nil, err
	}
	want := map[string]string{"windows": "Attic.exe", "linux": "attic-linux", "darwin": "Attic-mac.zip"}[runtime.GOOS]
	for _, a := range r.Assets {
		if a.Name != want {
			continue
		}
		b, err := githubGet(key, a.URL, "application/octet-stream", 10*time.Minute)
		if err != nil {
			return nil, err
		}
		if sum := sha256.Sum256(b); a.Digest != "sha256:"+hex.EncodeToString(sum[:]) {
			return nil, errors.New("the new version arrived damaged. Try again")
		}
		if runtime.GOOS != "darwin" {
			return b, nil
		}
		z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return nil, err
		}
		for _, f := range z.File {
			if path.Base(path.Dir(f.Name)) == "MacOS" && !f.FileInfo().IsDir() {
				in, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer in.Close()
				return io.ReadAll(in)
			}
		}
	}
	return nil, fmt.Errorf("version %s has no %s", r.Tag, want)
}

// installUpdate puts the newest version in the place of this program and starts it. The new one then
// asks this one to make way, as any newer Attic does.
func (l *Library) installUpdate() (err error) {
	busy := errors.New("Attic is busy with a game. Update when it is done")
	l.mu.Lock()
	if l.occupied() || l.update.Busy {
		l.mu.Unlock()
		return busy
	}
	l.update.Busy = true
	l.mu.Unlock()
	free := func() { l.mu.Lock(); l.update.Busy = false; l.mu.Unlock() }
	defer func() {
		if err != nil {
			free()
		} else {
			time.AfterFunc(20*time.Second, free) // still here: the new version did not take over
		}
	}()

	b, err := newProgram(l.key("github"))
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	next, old := exe+".new", exe+".old"
	defer os.Remove(next)
	if err := errors.Join(writeSynced(next, b), os.Chmod(next, 0o755)); err != nil {
		return err
	}
	if l.working() {
		return busy
	}
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil { // a running program can be renamed, but not overwritten
		return err
	}
	if err = os.Rename(next, exe); err == nil {
		if err = exec.Command(exe, append(os.Args[1:], "-quiet")...).Start(); err == nil {
			return nil
		}
		os.Remove(exe)
	}
	return errors.Join(err, os.Rename(old, exe))
}

// clearOld removes the version before this one, which may need a moment to close.
func clearOld() {
	exe, _ := os.Executable()
	for range 40 {
		if os.Remove(exe+".old") == nil || !exists(exe+".old") {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
