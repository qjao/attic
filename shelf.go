package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Job is a slow operation on one copy. They run one at a time, because they all wait for the same disk.
type Job struct {
	ID     int64  `json:"id"`
	Copy   string `json:"copy"`
	Title  string `json:"title"`
	Kind   string `json:"kind"` // "unpack", "pack" or "check"
	Done   int64  `json:"done"`
	Total  int64  `json:"total"`
	State  string `json:"state"` // "queued", "running" or "failed"
	Error  string `json:"error,omitempty"`
	start  bool   // start the game once unpacked
	cancel bool
}

var errCancelled = errors.New("cancelled")

// Stored says what a file looked like when it came out of the archive.
type Stored struct {
	Size int64  `json:"s"`
	Mod  int64  `json:"m"`
	CRC  uint32 `json:"c"`
}

const (
	alwaysHash   = 4 << 20 // smaller files are compared by content, because saves are small and precious
	keepCapsules = 5
	spareDisk    = 1 << 30
)

func (l *Library) enqueue(kind, id string, start bool) error {
	c := l.Copies[id]
	if c == nil {
		return errors.New("this game is no longer in the library")
	}
	if c.Source == "local" {
		return errors.New("Attic only unpacks, checks and packs away games from your drive")
	}
	kept := l.jobs[:0]
	for _, j := range l.jobs {
		if j.Copy == id && j.State != "failed" {
			return fmt.Errorf("%s is already being worked on", c.title())
		}
		if j.Copy != id {
			kept = append(kept, j)
		}
	}
	l.jobs = append(kept, &Job{ID: time.Now().UnixNano(), Copy: id, Title: c.title(), Kind: kind, Total: c.Unpacked, State: "queued", start: start})
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return nil
}

func (l *Library) worker() {
	for range l.wake {
		for {
			l.mu.Lock()
			var j *Job
			for _, x := range l.jobs {
				if x.State == "queued" {
					j = x
					break
				}
			}
			if j == nil {
				l.mu.Unlock()
				break
			}
			j.State = "running"
			c := *l.Copies[j.Copy]
			shelf := l.Settings.Shelf
			l.mu.Unlock()

			var err error
			switch j.Kind {
			case "unpack":
				err = l.unpack(j, c, shelf)
			case "pack":
				err = l.pack(j, c)
			case "check":
				err = l.check(j, c)
			}
			l.mu.Lock()
			if err != nil && !errors.Is(err, errCancelled) {
				j.State, j.Error = "failed", err.Error()
			} else {
				for i, x := range l.jobs {
					if x == j {
						l.jobs = append(l.jobs[:i:i], l.jobs[i+1:]...)
						break
					}
				}
			}
			l.touch()
			l.mu.Unlock()
			if err == nil && j.Kind == "unpack" && j.start {
				if err := l.start(j.Copy); err != nil {
					l.fail(j, err)
				}
			}
		}
	}
}

// fail shows an error that happened after its job was done.
func (l *Library) fail(j *Job, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	j.State, j.Error = "failed", err.Error()
	l.jobs = append(l.jobs, j)
}

// progress counts bytes and stops the copy when the user cancels.
type progress struct {
	l *Library
	j *Job
}

func (p progress) Write(b []byte) (int, error) {
	p.l.mu.Lock()
	defer p.l.mu.Unlock()
	if p.j.cancel {
		return 0, errCancelled
	}
	p.j.Done += int64(len(b))
	return len(b), nil
}

// Plan says whether a game fits, and which games to pack away first when it does not.
type Plan struct {
	Need  int64   `json:"need"`
	Short int64   `json:"short"` // still missing after packing everything in Evict
	Evict []Evict `json:"evict"`
}

type Evict struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Size  int64  `json:"size"`
	Last  int64  `json:"last"`
}

func (l *Library) plan(id string) Plan {
	need := l.Copies[id].Unpacked
	var used int64
	var out []Evict
	for _, c := range l.Copies {
		if c.Dir == "" {
			continue
		}
		used += c.Unpacked
		if _, busy := l.running[c.ID]; !busy && c.ID != id && !c.Missing {
			out = append(out, Evict{c.ID, c.title(), c.Unpacked, c.LastPlayed})
		}
	}
	short := int64(0)
	if free, err := freeSpace(l.Settings.Shelf); err == nil {
		short = need + spareDisk - free
	}
	if l.Settings.LimitGB > 0 {
		short = max(short, used+need-l.Settings.LimitGB<<30)
	}
	p := Plan{Need: need}
	sort.Slice(out, func(i, j int) bool { return out[i].Last < out[j].Last })
	for _, e := range out {
		if short <= 0 {
			break
		}
		p.Evict = append(p.Evict, e)
		short -= e.Size
	}
	p.Short = max(short, 0)
	return p
}

func safeDir(title string) string {
	s := strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return -1
		}
		return r
	}, title)
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60])
	}
	return strings.Trim(s, " .")
}

func (l *Library) manifest(id string) string { return filepath.Join(l.data, "manifests", id+".json") }

func (l *Library) unpack(j *Job, c Copy, shelf string) error {
	if c.Dir != "" {
		return nil
	}
	if err := os.MkdirAll(shelf, 0o755); err != nil {
		return err
	}
	if free, err := freeSpace(shelf); err == nil && free < c.Unpacked {
		return fmt.Errorf("not enough disk space: %s needs %s and %s is free", c.title(), human(c.Unpacked), human(free))
	}
	dest := filepath.Join(shelf, safeDir(c.title())+"-"+c.ID[:6])
	partial := dest + ".partial"
	if exists(dest) {
		return fmt.Errorf("%s already exists and Attic did not record it. Move it away first", dest)
	}
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	if err := os.MkdirAll(partial, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(partial)
	stored, err := extract(c.Main, partial, progress{l, j})
	if err != nil {
		return err
	}
	b, _ := json.Marshal(stored)
	if err := writeSynced(l.manifest(c.ID), b); err != nil {
		return err
	}
	if c.Capsule != "" {
		if _, err := extract(c.Capsule, partial, progress{l, j}); err != nil {
			return fmt.Errorf("could not put your saved files back: %w", err)
		}
	}
	if err := rename(partial, dest); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if x := l.Copies[c.ID]; x != nil {
		x.Dir, x.Checked, x.Problem = dest, time.Now().Unix(), ""
		if x.Approx {
			x.Approx, x.Unpacked = false, 0
			for _, s := range stored {
				x.Unpacked += s.Size
			}
		}
		if x.Kind == "unknown" || len(x.Targets) == 0 { // a tar that was only partly listed
			var es []Entry
			walkFolder(dest, func(e Entry, _ func() (io.ReadCloser, error)) error { es = append(es, e); return nil })
			n := classify(es, x.title())
			x.Kind, x.Platform, x.Targets, x.Files = n.Kind, n.Platforms, n.Targets, n.Files
		}
	}
	return nil
}

// rename retries, because virus scanners on Windows briefly hold files that were just written.
func rename(from, to string) (err error) {
	for i := range 10 {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i*50) * time.Millisecond)
	}
	return err
}

// extract writes a source into dir. os.Root keeps every write inside dir, whatever the archive's names say.
func extract(src, dir string, w io.Writer) (map[string]Stored, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	stored := map[string]Stored{}
	err = walkSource(src, func(e Entry, open func() (io.ReadCloser, error)) error {
		name := e.Name
		if runtime.GOOS == "windows" {
			name = strings.Map(func(r rune) rune {
				if strings.ContainsRune(`<>:"|?*`, r) {
					return '_'
				}
				return r
			}, name)
		}
		if name == "" {
			return nil
		}
		if e.Mode.IsDir() {
			return root.MkdirAll(name, 0o755)
		}
		if d := path.Dir(name); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
		if e.Mode&fs.ModeSymlink != 0 {
			target := e.Link
			if target == "" {
				var b strings.Builder
				if _, err := copyChecked(&b, e, open); err != nil {
					return err
				}
				target = b.String()
			}
			if path.IsAbs(target) || !filepath.IsLocal(path.Join(path.Dir(name), target)) {
				return fmt.Errorf("%s links to a place outside the game (%s)", name, target)
			}
			if runtime.GOOS == "windows" {
				return nil // links need special rights there, and only Mac and Linux builds use them
			}
			root.Remove(name)
			return root.Symlink(target, name)
		}
		if !e.Mode.IsRegular() {
			return nil
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, e.Mode.Perm()|0o644)
		if err != nil {
			return err
		}
		crc, err := copyChecked(io.MultiWriter(f, w), e, open)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
		if !e.Mod.IsZero() {
			root.Chtimes(name, e.Mod, e.Mod)
		}
		st, err := root.Stat(name)
		if err != nil {
			return err
		}
		stored[name] = Stored{st.Size(), st.ModTime().UnixNano(), crc}
		return nil
	})
	return stored, err
}

func (l *Library) check(j *Job, c Copy) error {
	err := walkSource(c.Main, func(e Entry, open func() (io.ReadCloser, error)) error {
		if e.Mode.IsDir() || e.Link != "" {
			return nil
		}
		_, err := copyChecked(progress{l, j}, e, open)
		return err
	})
	if errors.Is(err, errCancelled) {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if x := l.Copies[c.ID]; x != nil {
		x.Checked, x.Problem = time.Now().Unix(), ""
		if err != nil {
			x.Problem = err.Error()
		}
	}
	return err
}

// Change is a file the player or the game made or altered after unpacking.
type Change struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	New  bool   `json:"new"`
}

// changes compares an unpacked game with what came out of its archive.
func (l *Library) changes(c Copy) ([]Change, error) {
	b, err := os.ReadFile(l.manifest(c.ID))
	if err != nil {
		return nil, err
	}
	var stored map[string]Stored
	if err := json.Unmarshal(b, &stored); err != nil {
		return nil, err
	}
	out := []Change{}
	err = walkFolder(c.Dir, func(e Entry, open func() (io.ReadCloser, error)) error {
		if e.Mode.IsDir() {
			return nil
		}
		s, known := stored[e.Name]
		if !e.Mode.IsRegular() {
			if known || e.Mode&fs.ModeSymlink != 0 && filepath.IsLocal(path.Join(path.Dir(e.Name), e.Link)) {
				return nil // links inside the game come back with the archive
			}
			return fmt.Errorf("%s is a link to somewhere else. Remove it before packing this game away", e.Name)
		}
		if known && s.Size == e.Size {
			if e.Size > alwaysHash && s.Mod == e.Mod.UnixNano() {
				return nil
			}
			crc, err := copyChecked(io.Discard, e, open)
			if err != nil {
				return err
			}
			if crc == s.CRC {
				return nil
			}
		}
		out = append(out, Change{e.Name, e.Size, !known})
		return nil
	})
	return out, err
}

// pack frees the disk space of an unpacked game and keeps the files that changed.
// Nothing is deleted until the archive is readable and the kept files have been read back.
func (l *Library) pack(j *Job, c Copy) error {
	if c.Dir == "" {
		return nil
	}
	l.mu.Lock()
	_, busy := l.running[c.ID]
	l.mu.Unlock()
	if busy || procsUnder(c.Dir) {
		return fmt.Errorf("%s is still running", c.title())
	}
	readable := false
	err := walkSource(c.Main, func(Entry, func() (io.ReadCloser, error)) error { readable = true; return errEnough })
	if err != nil || !readable {
		return fmt.Errorf("the original of %s can't be read right now, so Attic kept the unpacked game. Is the drive connected?", c.title())
	}
	changed, err := l.changes(c)
	if err != nil {
		return err
	}
	capsule := ""
	if len(changed) > 0 {
		if capsule, err = l.saveCapsule(j, c, changed); err != nil {
			return fmt.Errorf("could not keep your changed files, so nothing was removed: %w", err)
		}
	}
	// Renaming first makes the removal all or nothing: it fails while any file is in use.
	trash := c.Dir + ".removing"
	if err := rename(c.Dir, trash); err != nil {
		return fmt.Errorf("a file of %s is in use: %w", c.title(), err)
	}
	l.mu.Lock()
	if x := l.Copies[c.ID]; x != nil {
		x.Dir, x.Capsule = "", capsule
	}
	l.touch()
	l.mu.Unlock()
	if err := l.save(); err != nil {
		return err
	}
	return os.RemoveAll(trash)
}

func (l *Library) saveCapsule(j *Job, c Copy, changed []Change) (string, error) {
	dir := filepath.Join(l.data, "saves", c.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	out := filepath.Join(dir, time.Now().Format("2006-01-02 150405.000")+".zip")
	tmp := out + ".tmp"
	defer os.Remove(tmp)
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	z := zip.NewWriter(f)
	for _, ch := range changed {
		if err = addToZip(z, filepath.Join(c.Dir, filepath.FromSlash(ch.Path)), ch.Path); err != nil {
			break
		}
	}
	if err := errors.Join(err, z.Close(), f.Sync(), f.Close()); err != nil {
		return "", err
	}
	n := 0
	err = walkZip(tmp, func(e Entry, open func() (io.ReadCloser, error)) error {
		n++
		_, err := copyChecked(io.Discard, e, open)
		return err
	})
	if err != nil {
		return "", err
	}
	if n != len(changed) {
		return "", fmt.Errorf("kept %d of %d files", n, len(changed))
	}
	if err := rename(tmp, out); err != nil {
		return "", err
	}
	if old, _ := filepath.Glob(filepath.Join(dir, "*.zip")); len(old) > keepCapsules {
		sort.Strings(old)
		for _, p := range old[:len(old)-keepCapsules] {
			os.Remove(p)
		}
	}
	return out, nil
}

func addToZip(z *zip.Writer, file, name string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	h, err := zip.FileInfoHeader(st)
	if err != nil {
		return err
	}
	h.Name, h.Method = name, zip.Deflate
	w, err := z.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

var reLeftover = regexp.MustCompile(`-[0-9a-f]{6}\.(partial|removing)$`)

// sweep removes what an interrupted unpack or removal left behind, and nothing else in that folder.
func (l *Library) sweep() {
	es, _ := os.ReadDir(l.Settings.Shelf)
	for _, e := range es {
		if e.IsDir() && reLeftover.MatchString(e.Name()) {
			os.RemoveAll(filepath.Join(l.Settings.Shelf, e.Name()))
		}
	}
}

func human(n int64) string {
	f, u := float64(n), 0
	for f >= 1000 && u < 4 {
		f /= 1024
		u++
	}
	return fmt.Sprintf("%.3g %s", f, []string{"B", "KB", "MB", "GB", "TB"}[u])
}
