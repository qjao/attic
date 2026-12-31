package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var hostOS = map[string]string{"darwin": "mac"}[runtime.GOOS]

func init() {
	if hostOS == "" {
		hostOS = runtime.GOOS
	}
}

// base is the folder the targets of a copy are relative to, or "" while it is still packed.
// Installers and disc images on the drive are used in place, since they only need to be read.
func (c *Copy) base() string {
	switch {
	case c.Dir != "":
		return c.Dir
	case c.Source == "local":
		return c.Path
	case c.Source == "file":
		return filepath.Dir(c.Main)
	case c.Source == "folder" && c.Kind == "installer":
		return c.Main
	}
	return ""
}

// target picks what to start on this computer.
func (c *Copy) target() string {
	if c.Launch != "" {
		return c.Launch
	}
	for _, t := range c.Targets {
		if t.OS == hostOS {
			return t.Path
		}
	}
	if _, err := exec.LookPath("wine"); err == nil && hostOS == "linux" {
		for _, t := range c.Targets {
			if t.OS == "windows" {
				return t.Path
			}
		}
	}
	return ""
}

// start launches a ready game, runs its installer, or opens its disc image.
func (l *Library) start(id string) error {
	l.mu.Lock()
	p := l.Copies[id]
	if p == nil {
		l.mu.Unlock()
		return errors.New("this game is no longer in the library")
	}
	c := *p
	shelf := l.Settings.Shelf
	_, busy := l.running[id]
	l.mu.Unlock()
	if busy {
		return fmt.Errorf("%s is already running", c.title())
	}
	base := c.base()
	if base == "" {
		return fmt.Errorf("%s has to be unpacked first", c.title())
	}
	if c.Kind == "disc" {
		img := c.Main
		if c.Dir != "" {
			img = ""
			var size int64
			walkFolder(c.Dir, func(e Entry, _ func() (io.ReadCloser, error)) error {
				if strings.EqualFold(filepath.Ext(e.Name), ".iso") && e.Size > size {
					img, size = filepath.Join(c.Dir, filepath.FromSlash(e.Name)), e.Size
				}
				return nil
			})
			if img == "" {
				return openPath(c.Dir)
			}
		}
		before := installedPrograms()
		if err := openPath(img); err != nil {
			return err
		}
		go l.watchInstall(c, before, nil)
		return nil
	}
	t := c.target()
	if t == "" {
		if len(c.Platform) > 0 && c.Platform[0] != hostOS {
			return fmt.Errorf("%s is a %s build, which this computer can't run", c.title(), strings.Join(c.Platform, " and "))
		}
		return fmt.Errorf("Attic could not tell which file starts %s. Pick it under Starts with", c.title())
	}
	full := filepath.Join(base, filepath.FromSlash(t))
	if c.Kind != "installer" {
		_, err := l.launch(c, full, base, nil)
		return err
	}
	before := installedPrograms()
	ended, err := l.launch(c, full, base, installTo(full, filepath.Join(shelf, safeDir(c.title()))))
	if err == nil {
		go l.watchInstall(c, before, ended)
	}
	return err
}

// launch starts a program and counts the time until nothing from dir is running any more. Then it closes ended.
func (l *Library) launch(c Copy, file, dir string, args []string) (ended chan struct{}, err error) {
	cmd := command(file)
	cmd.Args = append(cmd.Args, args...)
	cmd.Dir = filepath.Dir(file)
	begin := time.Now()
	l.mu.Lock()
	l.running[c.ID] = begin // now, because Windows may ask for permission first
	l.touch()
	l.mu.Unlock()
	wait := func() { cmd.Wait() }
	if err = cmd.Start(); err != nil && needsAdmin(err) {
		wait, err = startAsAdmin(file, args)
	}
	if err != nil {
		log.Printf("start %s: %v", file, err)
		l.mu.Lock()
		delete(l.running, c.ID)
		l.touch()
		l.mu.Unlock()
		return nil, fmt.Errorf("could not start %s: %w", filepath.Base(file), err)
	}
	ended = make(chan struct{})
	l.mu.Lock()
	if x := l.Copies[c.ID]; x != nil {
		x.LastPlayed = begin.Unix()
	}
	l.touch()
	l.mu.Unlock()
	go func() {
		defer close(ended)
		wait()
		end := time.Now()
		// Launchers start the real game and quit, so give a child ten seconds to show up.
		for time.Since(end) < 10*time.Second {
			if procsUnder(dir) {
				end = time.Now()
			}
			time.Sleep(2 * time.Second)
		}
		l.mu.Lock()
		delete(l.running, c.ID)
		if x := l.Copies[c.ID]; x != nil && c.Kind != "installer" {
			x.Played += int64(end.Sub(begin).Seconds())
			x.LastPlayed = end.Unix()
		}
		l.touch()
		l.mu.Unlock()
		l.lookForSaves()
		if c.Kind == "installer" {
			l.scanLocal() // some installers never tell Windows where they put the game
		}
	}()
	return ended, nil
}

// installTo makes an installer suggest dir. Only Inno Setup, the most common kind for games, is known
// to take it; anything else gets no arguments and asks for a folder as usual.
func installTo(file, dir string) []string {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	head, _ := io.ReadAll(io.LimitReader(f, 8<<20))
	if !bytes.Contains(head, []byte("JR.Inno.Setup")) {
		return nil
	}
	return []string{"/DIR=" + dir}
}

func command(file string) *exec.Cmd {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".app":
		return exec.Command("open", "-W", file)
	case ".msi":
		return exec.Command("msiexec", "/i", file)
	case ".dmg", ".pkg":
		return exec.Command("open", file)
	}
	if runtime.GOOS != "windows" {
		if targetOS(file) == "windows" {
			return exec.Command("wine", file)
		}
		if st, err := os.Stat(file); err == nil && st.Mode()&0o100 == 0 {
			os.Chmod(file, st.Mode()|0o755) // zips made on Windows lose the executable bit
		}
	}
	return exec.Command(file)
}

// watchInstall waits for the installer that was just opened to register a new program,
// then points the game at it, so nobody has to go and find the installed files.
// ended closes when the installer has quit. It is nil for a disc image, which gives no sign of that.
func (l *Library) watchInstall(c Copy, before map[string]Program, ended chan struct{}) {
	if before == nil {
		return
	}
	var quit time.Time
	for end := time.Now().Add(2 * time.Hour); time.Now().Before(end); time.Sleep(3 * time.Second) {
		if quit.IsZero() {
			select {
			case <-ended:
				quit = time.Now()
			default:
			}
		}
		l.mu.Lock()
		others := map[string]bool{}
		for _, x := range l.Copies {
			if x.Source != "local" {
				others[titleKey(x.title())] = true
			}
		}
		l.mu.Unlock()
		programs := installedPrograms()
		if p, ok := installed(c.title(), before, programs, others, !quit.IsZero(), ended == nil || !quit.IsZero() && time.Since(quit) < time.Minute); ok {
			l.addLocal(p.Dir, programs, &c, "")
			return
		}
	}
}

// installed picks the program that the installer of a game added. One with the game's name is it. Without
// that, guess allows the only new game that has no other game's name. Several installers can run at once.
func installed(title string, before, now map[string]Program, others map[string]bool, ended, guess bool) (Program, bool) {
	maybe := map[string]Program{}
	for key, p := range now {
		names := []string{titleKey(parseName(filepath.Base(p.Dir)).Title), titleKey(parseName(p.Name).Title)}
		named := slices.Contains(names, titleKey(title))
		if before[key] == p && !(named && ended) { // installing over an older copy can leave no trace here
			continue
		}
		if !named && (!guess || slices.ContainsFunc(names, func(n string) bool { return others[n] })) || !isGame(p.Dir, title) {
			continue
		}
		if named {
			return p, true
		}
		maybe[p.Dir] = p
	}
	for _, p := range maybe {
		return p, len(maybe) == 1
	}
	return Program{}, false
}

func isGame(dir, title string) bool {
	if !exists(dir) {
		return false
	}
	var es []Entry
	walkFolder(dir, func(e Entry, _ func() (io.ReadCloser, error)) error { es = append(es, e); return nil })
	got := classify(es, title)
	return got.Kind == "portable" && slices.ContainsFunc(got.Targets, func(t Target) bool { return t.OS == hostOS && t.score > 0 })
}

func under(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && filepath.IsLocal(rel)
}

func within(p string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(d string) bool { return under(p, d) })
}
