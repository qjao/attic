// Attic is a game library that treats packed games as first-class citizens.
package main

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed ui
var ui embed.FS

func main() {
	conf, _ := os.UserConfigDir()
	data := flag.String("data", filepath.Join(conf, "Attic"), "where Attic keeps its own files")
	port := flag.Int("port", 8717, "port on this computer")
	stay := flag.Bool("stay", false, "keep running without a window")
	silent := flag.Bool("quiet", false, "start without opening a window")
	flag.Parse()
	if stepAside() {
		return
	}

	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	url := "http://" + addr
	ln, err := net.Listen("tcp", addr)
	if err != nil { // most likely a second click on the icon
		is := func(want string) bool {
			r, e := client.Get(url + "/api/hello")
			if e != nil {
				return false
			}
			defer r.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(r.Body, 64))
			return strings.HasPrefix(string(b), want)
		}
		if !is("attic") {
			log.Fatal(err)
		}
		if !is(hello()) { // another version of Attic: ask it to make way, which it does unless it is busy
			q, _ := http.NewRequest("POST", url+"/api/quit", strings.NewReader("{}"))
			q.Header.Set("X-Attic", "1")
			if r, e := client.Do(q); e == nil {
				r.Body.Close()
			}
			for i := 0; i < 20 && err != nil; i++ {
				time.Sleep(250 * time.Millisecond)
				ln, err = net.Listen("tcp", addr)
			}
		}
		if err != nil {
			if !*silent {
				openWindow(url)
			}
			return
		}
	}
	if err := os.MkdirAll(*data, 0o755); err != nil {
		log.Fatal(err)
	}
	if f, err := os.Create(filepath.Join(*data, "attic.log")); err == nil {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	}
	l, err := openLibrary(*data)
	if err != nil {
		log.Fatal(err)
	}
	l.sweep()
	go l.worker()
	go l.startScan()
	go clearOld()
	go func() {
		for range l.saveWake {
			l.findSaves()
		}
	}()
	go func() {
		for {
			if err := l.lookForUpdate(); err != nil {
				log.Print("update: ", err)
			}
			time.Sleep(12 * time.Hour)
		}
	}()

	s := &server{l: l, addr: addr, hello: hello(), quit: make(chan bool, 1)}
	web := &http.Server{Handler: s.routes()}
	go func() {
		if err := web.Serve(ln); err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	if !*stay && !*silent {
		if err := openWindow(url); err != nil {
			log.Print(err)
		}
	}
	log.Print("Attic is at ", url)

	// The page asks for news all the time. Three minutes of silence mean its window is closed.
	quiet := 0
	for tick := 0; ; tick++ {
		leave := false
		select {
		case leave = <-s.quit:
		case <-time.After(time.Second):
		}
		if err := l.save(); err != nil {
			log.Print("save: ", err)
		}
		if leave { // the one who asked gets an answer first
			wait, done := context.WithTimeout(context.Background(), time.Second)
			defer done()
			web.Shutdown(wait)
			return
		}
		if s.asked.Swap(false) || *stay || l.busy() {
			quiet = 0
		} else if quiet++; quiet > 180 {
			return
		}
	}
}

// hello names this very program file, so that a newer one can tell it is talking to an older one.
func hello() string {
	p, _ := os.Executable()
	st, err := os.Stat(p)
	if err != nil {
		return "attic"
	}
	return fmt.Sprint("attic ", st.Size(), " ", st.ModTime().Unix())
}

func (l *Library) busy() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.scan.Active || l.occupied()
}

// working is true while quitting would interrupt a game or a job. A scan can simply start again.
func (l *Library) working() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.occupied()
}

func (l *Library) occupied() bool {
	return len(l.running) > 0 || l.saving.Active || slices.ContainsFunc(l.jobs, func(j *Job) bool { return j.State != "failed" })
}

type server struct {
	l     *Library
	addr  string
	asked atomic.Bool
	hello string
	quit  chan bool
}

func (s *server) routes() http.Handler {
	files, _ := fs.Sub(ui, "ui")
	m := http.NewServeMux()
	m.Handle("GET /", http.FileServerFS(files))
	m.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, s.hello) })
	m.HandleFunc("GET /api/state", s.state)
	m.HandleFunc("GET /api/browse", s.browse)
	m.HandleFunc("GET /api/changes", s.changes)
	m.HandleFunc("GET /api/saves", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.l.savesOf(r.URL.Query().Get("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, 200, out)
	})
	m.HandleFunc("GET /api/find", func(w http.ResponseWriter, r *http.Request) {
		store := r.URL.Query().Get("store")
		items, used, err := s.l.find(store, r.URL.Query().Get("q"))
		if errors.Is(err, errItchKey) || errors.Is(err, errItchPage) {
			fail(w, err)
			return
		}
		if err != nil {
			fail(w, fmt.Errorf("%s did not answer: %w", storeNames[store], err))
			return
		}
		reply(w, 200, map[string]any{"items": append([]hit{}, items...), "used": used})
	})
	m.HandleFunc("GET /cover/{key}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, max-age=604800") // the address changes with the Steam entry
		http.ServeFile(w, r, s.l.coverFile(r.PathValue("key")))
	})
	m.HandleFunc("POST /api/{action}", s.act)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// This server can start programs, so it only answers its own page: the Host check stops
		// DNS rebinding, and the custom header stops other sites from posting to it.
		if r.Host != s.addr || r.Method != "GET" && r.Header.Get("X-Attic") == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://shared.akamai.steamstatic.com https://images.gog-statics.com https://img.itch.zone https://cdn1.epicgames.com https://cdn2.unrealengine.com; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-cache")
		m.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

// Game is every copy that shares a title.
type Game struct {
	Key     string     `json:"key"`
	Title   string     `json:"title"`
	Meta    *Meta      `json:"meta,omitempty"`
	Copies  []CopyView `json:"copies"` // best one first
	Compare Compare    `json:"compare"`
	Played  int64      `json:"played"`
	Last    int64      `json:"last"`
	Added   int64      `json:"added"`
	Adult   bool       `json:"adult,omitempty"`
	Own     *Own       `json:"own,omitempty"`
	Saves   *SaveInfo  `json:"saves,omitempty"`
	marks   *SaveMarks
	ownBy   string // the copy that Own is from
	marksBy string
	said    bool   // the user decided whether it is an adult game
	named   string // by the user, which beats the name on Steam
}

type CopyView struct {
	Copy
	Ready   bool   `json:"ready"`   // unpacked or installed
	InPlace bool   `json:"inPlace"` // can be opened straight from the drive
	Running bool   `json:"running"`
	Offline bool   `json:"offline"`
	Target  string `json:"target"`
	Key     string `json:"key"` // of its own title: one game can have copies with several

	Double bool   `json:"double,omitempty"` // the drive has another copy for the same system
	Twin   string `json:"twin,omitempty"`   // the copy with the same files
	Older  string `json:"older,omitempty"`  // the higher version that another copy has
}

// groupKeys gives titles that a store knows as one game the same key, whatever the spelling.
func (l *Library) groupKeys() func(*Copy) string {
	type entry struct {
		store string
		id    int
	}
	first := map[entry]string{}
	for k, m := range l.Meta {
		if e := (entry{m.Store, m.AppID}); m.AppID != 0 && !m.Near && (first[e] == "" || k < first[e]) {
			first[e] = k
		}
	}
	return func(c *Copy) string {
		k := titleKey(c.title())
		if m := l.Meta[k]; m != nil && m.AppID != 0 && !m.Near {
			return first[entry{m.Store, m.AppID}]
		}
		return k
	}
}

func (l *Library) games() []*Game {
	by := map[string]*Game{}
	key := l.groupKeys()
	for _, c := range l.Copies {
		k := key(c)
		g := by[k]
		if g == nil {
			g = &Game{Key: k, Title: c.title(), Meta: l.Meta[k], Added: c.Added}
			by[k] = g
		} else if c.title() < g.Title {
			g.Title = c.title() // any stable choice between spellings
		}
		if c.Rename != "" && (g.named == "" || c.Rename < g.named) {
			g.named = c.Rename
		}
		if c.Own != nil && (g.Own == nil || c.ID < g.ownBy) {
			g.Own, g.ownBy = c.Own, c.ID
		}
		if g.Saves == nil {
			g.Saves = l.saves[c.ID]
		}
		if c.Saves != nil && (g.marks == nil || c.ID < g.marksBy) {
			g.marks, g.marksBy = c.Saves, c.ID
		}
		if c.Adult != nil {
			g.Adult, g.said = g.Adult || *c.Adult, true
		}
		g.Played += c.Played
		g.Last = max(g.Last, c.LastPlayed)
		g.Added = max(g.Added, c.Added)
		if c.Source == "local" && c.Missing {
			continue // uninstalled: only its play time is left
		}
		if c.Source != "local" && c.Dir == "" && len(l.Settings.Roots) > 0 && !within(c.Path, l.Settings.Roots) {
			continue // its folder was removed in Settings: only its name and marks are left
		}
		if c.Dir == "" && (within(c.Path, l.Settings.Ignore) || within(c.Main, l.Settings.Ignore)) {
			continue // what is unpacked stays in sight until it is packed away
		}
		on, known := l.online[c.Root]
		v := CopyView{Copy: *c, Offline: c.Missing || known && !on}
		_, v.Running = l.running[c.ID]
		v.Ready = c.Dir != "" || c.Source == "local" && c.Kind == "portable"
		v.InPlace = !v.Ready && c.base() != "" && !v.Offline
		v.Target = c.target()
		v.Key = titleKey(c.title())
		g.Copies = append(g.Copies, v)
	}
	out := make([]*Game, 0, len(by))
	for _, g := range by {
		if len(g.Copies) == 0 {
			continue
		}
		if !g.said && g.Meta != nil {
			g.Adult = g.Meta.Adult
		}
		if g.named != "" {
			g.Title = g.named
		} else if g.Meta != nil && g.Meta.Name != "" && !g.Meta.Near {
			g.Title = g.Meta.Name
		}
		sort.Slice(g.Copies, func(i, j int) bool {
			a, b := g.Copies[i], g.Copies[j]
			if x, y := a.rank(), b.rank(); x != y {
				return x > y
			}
			if a.Version != b.Version {
				return versionLess(b.Version, a.Version)
			}
			return a.Path < b.Path
		})
		g.Compare = compare(g.Copies)
		doubles(g.Copies)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (v CopyView) rank() (n int) {
	if v.Ready {
		n += 16
	}
	if !v.Update {
		n += 8
	}
	if v.Problem == "" && !v.Offline {
		n += 4
	}
	if slices.Contains(v.Platform, hostOS) {
		n += 2
	}
	return
}

func (s *server) state(w http.ResponseWriter, r *http.Request) {
	s.asked.Store(true)
	l := s.l
	l.mu.Lock()
	defer l.mu.Unlock()
	scan := l.scan
	for p, t := range l.reading { // name what takes longest: that is what the scan is waiting for
		if s := int(time.Since(t).Seconds()); scan.Note == "" || s > scan.For {
			scan.Note, scan.For = filepath.Base(p), s
		}
	}
	out := map[string]any{"rev": l.rev, "scan": scan, "covers": l.covers, "saving": l.saving, "jobs": append([]*Job{}, l.jobs...), "version": version, "update": l.update}
	if rev, _ := strconv.ParseInt(r.URL.Query().Get("rev"), 10, 64); rev != l.rev {
		free, _ := freeSpace(l.Settings.Shelf)
		out["games"], out["settings"], out["free"], out["host"] = l.games(), l.Settings, free, hostOS
		out["itch"], out["github"] = exists(l.keyFile("itch")), exists(l.keyFile("github"))
		off := []string{}
		for root, on := range l.online {
			if !on && slices.Contains(l.Settings.Roots, root) {
				off = append(off, root)
			}
		}
		out["offline"] = off
	}
	reply(w, 200, out)
}

func (s *server) browse(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("path")
	files := []string{}
	if dir == "" {
		home, _ := os.UserHomeDir()
		reply(w, 200, map[string]any{"path": "", "dirs": append(drives(), home), "files": files})
		return
	}
	dir = filepath.Clean(dir)
	fi, dirs, err := readDir(dir)
	if err != nil {
		fail(w, err)
		return
	}
	for i := range dirs {
		dirs[i] = filepath.Join(dir, dirs[i])
	}
	for _, f := range fi {
		if targetOS(f.Name()) != "" {
			files = append(files, filepath.Join(dir, f.Name()))
		}
	}
	up := filepath.Dir(dir)
	if up == dir {
		up = ""
	}
	free, _ := freeSpace(dir)
	reply(w, 200, map[string]any{"path": dir, "up": up, "dirs": append([]string{}, dirs...), "files": files, "free": free})
}

func (s *server) changes(w http.ResponseWriter, r *http.Request) {
	s.l.mu.Lock()
	p := s.l.Copies[r.URL.Query().Get("id")]
	if p == nil || p.Dir == "" {
		s.l.mu.Unlock()
		fail(w, errors.New("this game is not unpacked"))
		return
	}
	c := *p
	s.l.mu.Unlock()
	ch, err := s.l.changes(c)
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, ch)
}

var openURL = openPath // tests replace it

type request struct {
	ID       string
	Start    bool
	Evict    []string
	Title    *string
	Launch   *string
	Version  *string // of an installed game
	Unmatch  bool    // the store page is of a different game, or the game is in no store
	Confirm  bool    // the similar name is the right one
	Store    string  // for match, a key of storeNames
	App      int     // the entry in that store
	Ref      string  // the hit's Ref
	Key      string  // for itch.io, or for "github" as the Store; empty to forget it
	URL      string  // the store page for link
	Hide     *bool
	Adult    *bool
	Own      *Own   // the user's own details
	Picture  string // for Own: a new cover, as a data address
	What     string
	IDs      []string // for backup
	Dir      string   // with saves
	Name     string   // of a backup
	Settings *Settings
}

func (s *server) act(w http.ResponseWriter, r *http.Request) {
	var q request
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q); err != nil {
		fail(w, err)
		return
	}
	l := s.l
	var err error
	switch r.PathValue("action") {
	case "scan":
		l.startScan()
	case "settings":
		err = l.configure(q.Settings)
	case "start":
		err = l.start(q.ID)
	case "unpack":
		l.mu.Lock()
		c := l.Copies[q.ID]
		if c == nil {
			err = errors.New("this game is no longer in the library")
		} else if p := l.plan(q.ID); p.Short > 0 || len(p.Evict) > len(q.Evict) {
			l.mu.Unlock()
			reply(w, http.StatusConflict, p)
			return
		} else {
			for _, id := range q.Evict {
				err = errors.Join(err, l.enqueue("pack", id, false))
			}
			if err == nil {
				err = l.enqueue("unpack", q.ID, q.Start)
			}
		}
		l.mu.Unlock()
	case "pack", "check":
		l.mu.Lock()
		err = l.enqueue(r.PathValue("action"), q.ID, false)
		l.mu.Unlock()
	case "cancel": // also dismisses a failed job
		l.mu.Lock()
		l.jobs = slices.DeleteFunc(l.jobs, func(j *Job) bool {
			if j.Copy != q.ID {
				return false
			}
			j.cancel = true
			return j.State != "running"
		})
		l.mu.Unlock()
	case "edit":
		err = l.edit(q)
		l.lookForSaves()
	case "match":
		err = l.match(q.ID, q.Store, q.App, q.Ref)
		l.lookForSaves()
	case "key":
		err = l.setKey(q.Store, q.Key)
	case "update":
		err = l.installUpdate()
	case "backup":
		out, err := l.backUp(q.IDs)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, 200, out)
		return
	case "putback":
		err = l.putBack(q.ID, q.Name)
		l.lookForSaves()
	case "picksaves":
		err = l.pickSaves(q.ID, q.Dir)
	case "opensaves":
		err = l.openSaves(q.ID, q.Dir)
	case "quit":
		if l.working() {
			err = errors.New("Attic is busy with a game")
			break
		}
		select {
		case s.quit <- true:
		default:
		}
	case "open":
		err = l.open(q)
	case "link": // the window is Edge, so a plain link would ignore the user's default browser
		if u, bad := url.Parse(q.URL); bad != nil || u.Scheme != "https" || !slices.Contains([]string{"store.steampowered.com", "www.gog.com", "itch.io", "store.epicgames.com", "github.com"}, u.Host) && !strings.HasSuffix(u.Host, ".itch.io") {
			err = errors.New("Attic only opens pages of the stores it knows")
		} else {
			err = openURL(u.String())
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, map[string]bool{"ok": true})
}

func (l *Library) configure(n *Settings) error {
	if n == nil {
		return errors.New("no settings given")
	}
	n.Shelf = strings.TrimSpace(n.Shelf)
	if !filepath.IsAbs(n.Shelf) {
		return errors.New("choose a full path for unpacked games")
	}
	n.Shelf = filepath.Clean(n.Shelf)
	roots := []string{}
	for _, r := range n.Roots {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		if !filepath.IsAbs(r) {
			return fmt.Errorf("%s is not a full path", r)
		}
		r = filepath.Clean(r)
		// The library folder belongs to the user and to other programs: Attic never writes there.
		if under(n.Shelf, r) || under(r, n.Shelf) {
			return fmt.Errorf("unpacked games can't go inside %s, because Attic never writes to your library", r)
		}
		if _, err := os.ReadDir(r); err != nil {
			l.mu.Lock()
			known := slices.Contains(l.Settings.Roots, r)
			l.mu.Unlock()
			if !known {
				return fmt.Errorf("can't read %s: %w", r, err)
			}
		}
		same := false
		for _, x := range roots {
			switch in, holds := under(r, x), under(x, r); {
			case in && holds:
				same = true
			case in:
				return fmt.Errorf("%s is inside %s, which Attic reads already", r, x)
			case holds:
				return fmt.Errorf("%s is inside %s, so you can remove it from the list", x, r)
			}
		}
		if !same {
			roots = append(roots, r)
		}
	}
	if n.Backups = strings.TrimSpace(n.Backups); n.Backups == "" {
		n.Backups = usualBackups()
	}
	if !filepath.IsAbs(n.Backups) {
		return errors.New("choose a full path for backups of saves")
	}
	n.Backups = filepath.Clean(n.Backups)
	for _, r := range append([]string{n.Shelf}, roots...) {
		if under(n.Backups, r) {
			return fmt.Errorf("backups of saves can't go inside %s, because Attic looks for games there", r)
		}
	}
	ignore := []string{}
	for _, d := range n.Ignore {
		if d = strings.TrimSpace(d); d == "" {
			continue
		}
		if !filepath.IsAbs(d) {
			return fmt.Errorf("%s is not a full path", d)
		}
		d = filepath.Clean(d)
		for _, r := range append([]string{n.Shelf}, roots...) {
			if under(r, d) {
				return fmt.Errorf("Attic can't ignore %s, because you told it to look for games in %s", d, r)
			}
		}
		if !within(d, ignore) {
			ignore = append(ignore, d)
		}
	}
	if err := os.MkdirAll(n.Shelf, 0o755); err != nil {
		return err
	}
	n.Ignore = ignore
	n.Roots, n.LimitGB = roots, max(0, n.LimitGB)
	l.mu.Lock()
	l.Settings = *n
	l.touch()
	l.mu.Unlock()
	l.startScan()
	return nil
}

func (l *Library) edit(q request) error {
	l.mu.Lock()
	c := l.Copies[q.ID]
	if c == nil {
		l.mu.Unlock()
		return errors.New("this game is no longer in the library")
	}
	if q.Launch != nil && filepath.IsAbs(*q.Launch) {
		from := *c
		l.mu.Unlock()
		return l.link(from, *q.Launch)
	}
	if q.Own != nil {
		if err := l.own(c, q.Own, q.Picture); err != nil {
			l.mu.Unlock()
			return err
		}
	}
	if q.Hide != nil || q.Adult != nil || q.Own != nil {
		key := l.groupKeys()
		for _, x := range l.Copies {
			if key(x) != key(c) {
				continue
			}
			if q.Hide != nil {
				x.Hidden = *q.Hide
			}
			if q.Adult != nil {
				x.Adult = q.Adult
			}
			if q.Own != nil {
				if x.Own = q.Own; reflect.DeepEqual(*q.Own, Own{}) {
					x.Own = nil
				}
			}
		}
	}
	if q.Title != nil { // rename every copy of the game, so they stay together
		key := l.groupKeys()
		t, old, titles := strings.TrimSpace(*q.Title), key(c), l.sameGame(c)
		for _, x := range l.Copies {
			if key(x) == old {
				x.Rename = t // empty goes back to the folder's title
			}
		}
		if m, k := l.Meta[old], titleKey(c.title()); m != nil && m.Chosen && m.AppID != 0 && l.Meta[k] == nil { // a store page picked by hand stays
			n := *m
			if b, err := os.ReadFile(l.coverFile(old)); err == nil {
				n.Cover = os.WriteFile(l.coverFile(k), b, 0o644) == nil
			}
			for _, x := range titles { // nothing has these titles any more
				delete(l.Meta, x)
			}
			l.Meta[k] = &n
		}
	}
	if q.Version != nil && c.Source == "local" {
		c.Known, c.KnownBy = strings.TrimLeft(strings.TrimSpace(*q.Version), "vV "), "set by you"
		c.Version, c.VersionBy = c.Known, c.KnownBy // clearing it lets the next scan guess again
	}
	if q.Unmatch {
		l.Meta[titleKey(c.title())] = &Meta{Chosen: true} // copies with another title keep the match
	}
	if m := l.Meta[titleKey(c.title())]; q.Confirm && m != nil {
		m.Near, m.Chosen = false, true
	}
	if q.Launch != nil {
		c.Launch = *q.Launch
	}
	l.touch()
	steam := l.Settings.Steam && q.Title != nil
	l.mu.Unlock()
	if steam {
		l.startCovers()
	}
	return nil
}

// own tidies the details the user wrote and stores a new cover. The caller holds the lock.
func (l *Library) own(c *Copy, n *Own, picture string) error {
	for _, s := range []*string{&n.About, &n.Year, &n.Studio, &n.Genres} {
		*s = strings.TrimSpace(*s)
	}
	var tags []string
	for _, t := range n.Tags {
		if t = strings.Join(strings.Fields(t), " "); t != "" && !slices.ContainsFunc(tags, func(x string) bool { return strings.EqualFold(x, t) }) {
			tags = append(tags, t)
		}
	}
	n.Tags = tags
	if n.Cover != "" && !slices.ContainsFunc(slices.Collect(maps.Values(l.Copies)), func(x *Copy) bool { return x.Own != nil && x.Own.Cover == n.Cover }) {
		n.Cover = "" // it can only be kept, not named
	}
	if picture == "" {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(picture, "data:image/jpeg;base64,"))
	if err != nil || http.DetectContentType(b) != "image/jpeg" {
		return errors.New("this picture can't be used")
	}
	// shortcut: a replaced picture stays in the covers folder, clean up if that ever takes real space
	n.Cover = fmt.Sprintf("own-%d", time.Now().UnixMilli()) // a title's key has no hyphen
	return os.WriteFile(l.coverFile(n.Cover), b, 0o644)
}

func (l *Library) open(q request) error {
	l.mu.Lock()
	c := l.Copies[q.ID]
	if c == nil {
		l.mu.Unlock()
		return errors.New("this game is no longer in the library")
	}
	p := c.Path
	if c.Source == "file" || p == c.Main && c.Source == "archive" {
		p = filepath.Dir(p)
	}
	switch q.What {
	case "game":
		p = c.Dir
	case "saves":
		p = filepath.Join(l.data, "saves", c.ID)
	}
	l.mu.Unlock()
	if !exists(p) {
		return fmt.Errorf("%s is not there", p)
	}
	return openPath(p)
}
