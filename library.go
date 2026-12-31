package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Copy is one release on the drive: a folder or an archive. Several copies can belong to one game.
type Copy struct {
	ID       string   `json:"id"`
	Root     string   `json:"root"`
	Path     string   `json:"path"`             // the folder or file as it sits in the library
	Main     string   `json:"main"`             // what to open: an archive's first volume, a disc image, or the folder
	Source   string   `json:"source"`           // "archive", "folder" or "file"; "local" for a game installed on this computer
	Extras   []string `json:"extras,omitempty"` // other archives in the same folder
	Parts    int      `json:"parts,omitempty"`
	Stamp    string   `json:"stamp"` // changes when the source does
	Size     int64    `json:"size"`
	Unpacked int64    `json:"unpacked"`
	Approx   bool     `json:"approx,omitempty"`
	Files    int      `json:"files"`
	Kind     string   `json:"kind"`
	Platform []string `json:"platforms"`
	Targets  []Target `json:"targets,omitempty"`
	Problem  string   `json:"problem,omitempty"`
	Missing  bool     `json:"missing,omitempty"` // not on the drive at the last complete scan
	Added    int64    `json:"added"`

	Title     string   `json:"title"`
	Rename    string   `json:"rename,omitempty"`
	Version   string   `json:"version,omitempty"`
	VersionBy string   `json:"versionBy,omitempty"` // how the version of an installed game is known
	Known     string   `json:"known,omitempty"`     // version Attic installed here, or the user typed in
	KnownBy   string   `json:"knownBy,omitempty"`
	Linked    bool     `json:"linked,omitempty"` // tied to a drive copy by an installer or by hand
	Marks     []string `json:"marks,omitempty"`  // largest files, to recognise the same build
	Update    bool     `json:"update,omitempty"`

	Dir     string `json:"dir,omitempty"`     // where it is unpacked
	Launch  string `json:"launch,omitempty"`  // chosen by the user, relative to the game's folder
	Capsule string `json:"capsule,omitempty"` // zip with the files the player changed

	Played     int64 `json:"played,omitempty"`
	LastPlayed int64 `json:"lastPlayed,omitempty"`
	Checked    int64 `json:"checked,omitempty"`

	Hidden bool       `json:"hidden,omitempty"`
	Adult  *bool      `json:"adult,omitempty"` // the user's word, which beats Steam's label
	Own    *Own       `json:"own,omitempty"`
	Saves  *SaveMarks `json:"saves,omitempty"`
	Rules  int        `json:"rules,omitempty"` // the value of rules when it was read
}

// rules goes up when Attic learns to read releases better, so that known ones are read once more.
const rules = 2

func (c *Copy) title() string {
	if c.Rename != "" {
		return c.Rename
	}
	return c.Title
}

// Own is what the user wrote about a game. It beats the store's word; what is empty comes from the store.
type Own struct {
	About  string   `json:"about,omitempty"`
	Year   string   `json:"year,omitempty"`
	Studio string   `json:"studio,omitempty"`
	Genres string   `json:"genres,omitempty"`
	Tags   []string `json:"tags,omitempty"`
	Cover  string   `json:"cover,omitempty"` // key of the user's picture for coverFile
}

// Meta is what a store knows about a title.
type Meta struct {
	Store  string   `json:"store,omitempty"` // empty for Steam, else a key of storeNames
	AppID  int      `json:"appid,omitempty"`
	Page   string   `json:"page,omitempty"` // address of the store page; Steam's follows from the AppID
	Name   string   `json:"name,omitempty"`
	Near   bool     `json:"near,omitempty"`   // similar name, not the same
	Chosen bool     `json:"chosen,omitempty"` // by the user; without an AppID, the game is in no store
	Cover  bool     `json:"cover,omitempty"`
	Wide   bool     `json:"wide,omitempty"` // only the wide store picture was found, not the portrait cover
	About  string   `json:"about,omitempty"`
	Year   string   `json:"year,omitempty"`
	Studio string   `json:"studio,omitempty"`
	Genres string   `json:"genres,omitempty"`
	Tags   []string `json:"tags,omitempty"` // Steam's, the most voted first
	Adult  bool     `json:"adult,omitempty"`
}

type Settings struct {
	Roots   []string `json:"roots"`
	Ignore  []string `json:"ignore"` // folders that Attic does not look in
	Shelf   string   `json:"shelf"`  // where games are unpacked
	LimitGB int64    `json:"limitGB"`
	Steam   bool     `json:"steam"`
	Backups string   `json:"backups"` // where backups of saves go
}

type Library struct {
	mu       sync.Mutex
	localMu  sync.Mutex // one look at the installed games at a time
	data     string
	rev      int64
	saved    int64
	Settings Settings         `json:"settings"`
	Copies   map[string]*Copy `json:"copies"`
	Meta     map[string]*Meta `json:"meta"`
	Matching int              `json:"matching"` // the matching version behind Meta

	scan    Progress
	covers  Progress
	reading map[string]time.Time // what the scan is working on, and since when
	jobs    []*Job
	wake    chan struct{}
	running map[string]time.Time
	online  map[string]bool
	update  Update

	saving    Progress             // backups being made
	saves     map[string]*SaveInfo // by copy
	listed    map[string]*listed   // what the list of saves says about these games, by "steam 123" and by title
	listTried time.Time
	saveWake  chan struct{}
	steamTags map[int]string // names of Steam's numbered tags, once asked for
}

type Progress struct {
	Active bool   `json:"active"`
	Done   int    `json:"done"`
	Total  int    `json:"total"`
	Note   string `json:"note,omitempty"`
	For    int    `json:"for,omitempty"` // seconds spent on what Note names
}

func openLibrary(data string) (*Library, error) {
	l := &Library{data: data, rev: time.Now().UnixMilli(), Copies: map[string]*Copy{}, Meta: map[string]*Meta{}, wake: make(chan struct{}, 1), running: map[string]time.Time{}, reading: map[string]time.Time{}, online: map[string]bool{}, saveWake: make(chan struct{}, 1)}
	home, _ := os.UserHomeDir()
	l.Settings = Settings{Roots: []string{}, Ignore: []string{}, Shelf: filepath.Join(home, "Attic Games"), Steam: true}
	for _, d := range []string{"saves", "manifests", "covers"} {
		if err := os.MkdirAll(filepath.Join(data, d), 0o755); err != nil {
			return nil, err
		}
	}
	b, err := os.ReadFile(l.file())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(b, l); err != nil {
			return nil, fmt.Errorf("%s is damaged (%w). Attic has not touched it; the previous version is library.json.bak", l.file(), err)
		}
	}
	if l.Settings.Backups == "" {
		l.Settings.Backups = usualBackups()
	}
	l.saved = l.rev
	if l.Matching < matching {
		for k, m := range l.Meta {
			// Titles that Steam did not know get another try. A cover without a match is one the user refused.
			if l.Matching < 1 && m.AppID == 0 && !m.Chosen && !exists(l.coverFile(k)) {
				delete(l.Meta, k)
			}
			m.Wide = m.Cover && isWide(l.coverFile(k))
		}
		if l.Matching < 3 {
			l.dropWrongLinks()
		}
		l.Matching = matching
		l.touch()
	}
	return l, nil
}

// dropWrongLinks undoes what watchInstall did up to version 1.3: a game that waited for its installer took
// the next program that anything installed. A game that the user linked by hand has a Launch.
func (l *Library) dropWrongLinks() {
	drive := map[string]bool{}
	for _, c := range l.Copies {
		if c.Source != "local" {
			drive[titleKey(c.title())] = true
		}
	}
	for id, c := range l.Copies {
		if c.Source != "local" || !c.Linked || c.Launch != "" || c.Rename == "" || titleKey(c.Rename) == titleKey(c.Title) {
			continue
		}
		if drive[titleKey(c.Title)] {
			c.Rename = ""
		} else if !under(c.Path, l.Settings.Shelf) {
			delete(l.Copies, id)
		}
	}
}

func (l *Library) file() string { return filepath.Join(l.data, "library.json") }

// touch marks a change; the caller holds the lock. The saver writes it out within a second.
func (l *Library) touch() { l.rev++ }

func (l *Library) save() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.saved == l.rev {
		return nil
	}
	b, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return err
	}
	tmp := l.file() + ".tmp"
	if err := writeSynced(tmp, b); err != nil {
		return err
	}
	if old, err := os.ReadFile(l.file()); err == nil {
		os.WriteFile(l.file()+".bak", old, 0o644)
	}
	if err := os.Rename(tmp, l.file()); err != nil {
		return err
	}
	l.saved = l.rev
	return nil
}

func writeSynced(p string, b []byte) error {
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

// found is a release seen on the drive, before its contents are read.
type found struct {
	Copy
	name string // the name to parse
	err  error

	inside string // set when the folder holds several games: where they are
}

var (
	reSkipDir   = regexp.MustCompile(`(?i)^(\..*|\$recycle\.bin|system volume information|@eadir|#recycle|lost\+found)$`)
	reContainer = regexp.MustCompile(`(?i)^(windows|win|pc|linux|mac|macos|osx|games?|installers?|archives?|repacks?|gog|itch(\.io)?|[a-z]|[0-9]|0-9|[a-z] ?- ?[a-z]|new|unsorted)$`)
	reDownload  = regexp.MustCompile(`(?i)\.(!qb|!ut|part|crdownload|aria2)$`)
	rePart      = regexp.MustCompile(`(?i)^_?(updates?|patch(es)?|hotfix|(no)?dlcs?|add-?ons?|crack|(no)?dvd|fix|bonus|extras?|goodies|ost|soundtrack|music|art ?book|manual|docs?|data|bin(aries)?|x?(32|64|86)([ \-]?bit)?|win(32|64|dows)?|linux(32|64)?|mac(os)?|engine|redist|_?commonredist|support|tools?|launcher|server|client|editor|plugins?|mods?|lib|games?|setup|installers?|part|disc|disk|cd|proof|sample|languages?)([^a-z].*)?$`)
	reLoose     = regexp.MustCompile(`(?i)\.(exe|msi|sh|appimage|dmg|iso)$`)
)

var errDownload = errors.New("this is still downloading")

func readDir(dir string) (files []fs.FileInfo, dirs []string, err error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range es {
		if e.IsDir() {
			if !reSkipDir.MatchString(e.Name()) {
				dirs = append(dirs, e.Name())
			}
		} else if i, err := e.Info(); err == nil && !strings.HasPrefix(e.Name(), ".") {
			files = append(files, i)
		}
	}
	return
}

// discover lists the releases under dir. Each folder is one release, unless its name says it only sorts others.
func discover(root, dir string, depth int, ignore []string, emit func(found)) error {
	files, dirs, err := readDir(dir)
	if err != nil {
		return err
	}
	for _, s := range groupArchives(files) {
		emit(archiveFound(root, dir, filepath.Join(dir, s.First), s.Base, s))
	}
	for _, f := range files {
		if reLoose.MatchString(f.Name()) {
			p := filepath.Join(dir, f.Name())
			emit(found{name: strings.TrimSuffix(f.Name(), filepath.Ext(f.Name())), Copy: Copy{Root: root, Path: p, Main: p, Source: "file", Size: f.Size(),
				Stamp: fmt.Sprint(f.Size(), f.ModTime().Unix())}})
		}
	}
	var errs []error
	for _, d := range dirs {
		p := filepath.Join(dir, d)
		if within(p, ignore) {
			continue
		}
		if depth < 3 && reContainer.MatchString(d) {
			errs = append(errs, discover(root, p, depth+1, ignore, emit))
			continue
		}
		f := inspect(root, p)
		if within(f.Main, ignore) { // everything it has is one folder further down
			continue
		}
		if depth < 3 && f.inside != "" {
			errs = append(errs, discover(root, f.inside, depth+1, ignore, emit))
			continue
		}
		emit(f)
	}
	return errors.Join(errs...)
}

func archiveFound(root, dir, first, name string, s archiveSet) found {
	f := found{name: name, Copy: Copy{Root: root, Path: first, Main: first, Source: "archive", Parts: len(s.Parts), Size: s.Size, Stamp: fmt.Sprint(s.Size, s.Mod, len(s.Parts))}}
	if s.Missing != "" {
		f.err = errors.New(s.Missing)
	}
	return f
}

// inspect decides what one release folder holds: a ready game, an installer, archives, or a disc image.
func inspect(root, dir string) found {
	name := filepath.Base(dir)
	inner := dir
	fail := func(err error) found {
		return found{name: name, err: err, Copy: Copy{Root: root, Path: dir, Main: dir, Source: "folder"}}
	}
	files, dirs, err := readDir(inner)
	if err != nil {
		return fail(err)
	}
	for i := 0; i < 3 && len(dirs) == 1 && !hasPayload(files) && !strings.HasSuffix(strings.ToLower(dirs[0]), ".app"); i++ {
		inner = filepath.Join(inner, dirs[0])
		if files, dirs, err = readDir(inner); err != nil {
			return fail(err)
		}
	}
	var stamp strings.Builder
	runnable := false
	var disc fs.FileInfo
	for _, f := range files {
		fmt.Fprint(&stamp, f.Name(), f.Size(), f.ModTime().Unix(), "\n")
		n := f.Name()
		if reDownload.MatchString(n) {
			return fail(errDownload)
		}
		if targetOS(n) != "" && !reNotGame.MatchString(n) {
			runnable = true
		}
		if strings.EqualFold(filepath.Ext(n), ".iso") && (disc == nil || f.Size() > disc.Size()) {
			disc = f
		}
	}
	fmt.Fprint(&stamp, dirs)
	sum := sha256.Sum256([]byte(stamp.String()))
	c := Copy{Root: root, Path: dir, Main: inner, Source: "folder", Stamp: hex.EncodeToString(sum[:8])}
	if runnable {
		return found{name: name, Copy: c}
	}
	sets := groupArchives(files)
	if holdsGames(name, inner, dirs, sets) {
		return found{name: name, Copy: c, inside: inner}
	}
	for i := range sets {
		sets[i].First = filepath.Join(inner, sets[i].First)
	}
	if len(sets) == 0 && disc == nil {
		for _, d := range dirs { // archives sorted into subfolders, such as "Game" and "Update"
			if sub, _, err := readDir(filepath.Join(inner, d)); err == nil {
				for _, s := range groupArchives(sub) {
					if hasRunnable(sub) {
						break
					}
					s.First = filepath.Join(inner, d, s.First)
					sets = append(sets, s)
				}
			}
		}
	}
	if len(sets) > 0 {
		sort.SliceStable(sets, func(i, j int) bool { return sets[i].Size > sets[j].Size })
		f := archiveFound(root, dir, sets[0].First, name, sets[0])
		f.Path, f.Stamp = dir, c.Stamp+f.Stamp
		for _, s := range sets[1:] {
			f.Extras = append(f.Extras, s.First)
		}
		return f
	}
	if disc != nil {
		c.Main, c.Source, c.Size = filepath.Join(inner, disc.Name()), "file", disc.Size()
	}
	return found{name: name, Copy: c}
}

// holdsGames tells a folder with several games in it from one game that comes in several pieces.
func holdsGames(name, dir string, dirs []string, sets []archiveSet) bool {
	games, stems, packed := map[string]bool{}, map[string]bool{}, 0
	for _, s := range sets {
		k := titleKey(parseName(s.Base).Title)
		if rePart.MatchString(s.Base) || games[k] {
			continue
		}
		games[k] = true
		// "game01.zip, game02.zip" and "game-aa, game-ab" are pieces of one thing.
		k = strings.TrimRight(k, "0123456789")
		stems[k[:max(0, len(k)-2)]] = true
	}
	if len(stems) < 3 {
		clear(games)
	}
	if len(dirs) > 1 {
		for _, d := range dirs {
			k := titleKey(parseName(d).Title)
			if rePart.MatchString(d) || games[k] {
				continue
			}
			files, _, err := readDir(filepath.Join(dir, d))
			if err != nil {
				continue
			}
			if len(groupArchives(files)) > 0 || slices.ContainsFunc(files, func(f fs.FileInfo) bool { return reDisc.MatchString(f.Name()) }) {
				packed++
			} else if !hasRunnable(files) {
				continue
			}
			games[k] = true
		}
	}
	return (len(games) > 2 || packed > 1) && !games[titleKey(parseName(name).Title)]
}

func hasRunnable(files []fs.FileInfo) bool {
	for _, f := range files {
		if targetOS(f.Name()) != "" {
			return true
		}
	}
	return false
}

// hasPayload is false for a folder with only notes and pictures next to its one subfolder.
func hasPayload(files []fs.FileInfo) bool {
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(f.Name())) {
		case ".nfo", ".txt", ".url", ".jpg", ".png", ".sfv", ".md5", ".ini", ".html", ".diz":
		default:
			return true
		}
	}
	return false
}

// index reads the file list of a release. It never unpacks, and never writes to the library folder.
func index(f *found) {
	h := sha256.New() // of names and sizes, so a release is recognised after it is moved or renamed
	n := parseName(f.name)
	f.Title, f.Version, f.Update = n.Title, n.Version, n.Update
	if f.err != nil {
		f.Problem = f.err.Error()
	} else if f.Source == "file" {
		base := filepath.Base(f.Main)
		fmt.Fprint(h, base, f.Size)
		c := classify([]Entry{{Name: base, Size: f.Size}}, f.Title)
		f.Kind, f.Platform, f.Targets, f.Files, f.Unpacked = c.Kind, c.Platforms, c.Targets, 1, f.Size
	} else {
		var es []Entry
		var err error
		f.Approx, err = listSource(f.Main, time.Minute, func(e Entry) {
			es = append(es, e)
			fmt.Fprintln(h, e.Name, e.Size)
		})
		c := classify(es, f.Title)
		if c.Kind == "unknown" && f.Source == "archive" && f.Path != f.Main {
			// The archive may only be game data: look at the folder around it instead.
			var around []Entry
			if _, e := listSource(f.Path, time.Minute, func(e Entry) { around = append(around, e) }); e == nil {
				if o := classify(around, f.Title); o.Kind == "portable" || o.Kind == "installer" {
					c, err = o, nil
					f.Source, f.Main, f.Parts, f.Extras, f.Approx = "folder", f.Path, 0, nil, false
				}
			}
		}
		f.Kind, f.Platform, f.Targets, f.Files, f.Unpacked = c.Kind, c.Platforms, c.Targets, c.Files, c.Size
		if f.Approx {
			f.Unpacked = max(f.Unpacked, f.Size*2)
		}
		f.Marks = fingerprint(es)
		if f.Source == "folder" || f.Source == "local" {
			f.Size = c.Size
		}
		if err != nil {
			f.Problem = err.Error()
		} else if slices.ContainsFunc(es, func(e Entry) bool { return f.Source == "folder" && reDownload.MatchString(e.Name) }) {
			f.Problem = errDownload.Error()
		} else if c.Files == 0 {
			f.Problem = "this folder is empty"
		} else if f.Kind == "unknown" && f.Source == "archive" && len(f.Extras) > 0 && slices.ContainsFunc(es, func(e Entry) bool { return archiveFormat(e.Name) != "" || reOldRar.MatchString(e.Name) }) {
			f.Problem = fmt.Sprintf("this game is cut into pieces and packed twice, in %d archives, which Attic can't unpack yet", len(f.Extras)+1)
		}
		if f.Version == "" && c.Kind == "installer" { // "lamp_keeper" holds "setup_lamp_keeper_2.3.exe"
			b := path.Base(c.Targets[0].Path)
			f.Version = parseName(strings.TrimSuffix(b, path.Ext(b))).Version
		}
		if b := filepath.Base(f.Main); f.Version == "" && f.Source == "archive" {
			f.Version = parseName(strings.TrimSuffix(b, filepath.Ext(b))).Version
		}
	}
	if n.Platform != "" && len(f.Platform) == 0 {
		f.Platform = []string{n.Platform}
	}
	if f.Kind == "" {
		f.Kind = "unknown"
	}
	f.ID, f.Rules = hex.EncodeToString(h.Sum(nil)[:8]), rules
}

func (l *Library) startScan() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.scan.Active || len(l.Settings.Roots) == 0 {
		return
	}
	l.scan = Progress{Active: true, Note: "Listing folders"}
	go l.runScan(append([]string(nil), l.Settings.Roots...))
}

func (l *Library) runScan(roots []string) {
	l.scanLocal() // quick, and it is what can be played right now
	seen := map[string]bool{}
	complete := map[string]bool{}
	l.mu.Lock()
	ignore := l.Settings.Ignore
	l.mu.Unlock()
	queue := make(chan found, 64)
	var wg sync.WaitGroup
	for range 4 { // enough to hide network latency without flooding a home server
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range queue {
				l.scanOne(f)
			}
		}()
	}
	for _, r := range roots {
		_, err := os.ReadDir(r)
		l.mu.Lock()
		l.online[r] = err == nil
		l.touch()
		l.mu.Unlock()
		if err != nil {
			log.Printf("scan %s: %v", r, err)
			continue
		}
		err = discover(r, r, 0, ignore, func(f found) {
			seen[f.Path] = true
			l.mu.Lock()
			l.scan.Total++
			l.mu.Unlock()
			queue <- f
		})
		if err != nil {
			log.Printf("scan %s: %v", r, err)
		}
		complete[r] = err == nil
	}
	close(queue)
	wg.Wait()

	l.mu.Lock()
	inRoots := map[string]bool{}
	for _, r := range roots {
		inRoots[r] = true
	}
	for id, c := range l.Copies {
		if c.Source == "local" {
			continue // scanLocal looks after these
		}
		if c.Dir != "" && !exists(c.Dir) && exists(filepath.Dir(c.Dir)) {
			c.Dir = "" // deleted by hand; the last saved files stay in the capsule
		}
		if seen[c.Path] || (inRoots[c.Root] && !complete[c.Root]) {
			continue // present, or its drive could not be read in full: keep everything
		}
		if c.Dir == "" && c.Capsule == "" && c.Played == 0 && c.Rename == "" && c.Launch == "" && !c.Hidden && c.Adult == nil && c.Own == nil && c.Saves == nil {
			delete(l.Copies, id)
		} else {
			c.Missing = true
		}
	}
	l.mu.Unlock()
	l.scanLocal() // again, now that every title on the drive is known

	l.mu.Lock()
	l.scan = Progress{}
	l.touch()
	steam, changed := l.Settings.Steam, !slices.Equal(roots, l.Settings.Roots) || !slices.Equal(ignore, l.Settings.Ignore)
	l.mu.Unlock()
	if changed { // the choice of folders changed meanwhile
		l.startScan()
		return
	}
	l.lookForSaves()
	if steam {
		l.startCovers()
	}
}

func (l *Library) scanOne(f found) {
	l.mu.Lock()
	var old *Copy
	for _, c := range l.Copies {
		if c.Path == f.Path && c.Source != "local" {
			old = c
			break
		}
	}
	fresh := old != nil && old.Rules == rules && old.Stamp == f.Stamp && old.Problem == "" && f.err == nil && (old.Marks != nil || old.Source == "file")
	l.reading[f.Path] = time.Now()
	l.mu.Unlock()
	if !fresh {
		index(&f)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.reading, f.Path)
	l.scan.Done++
	if fresh {
		if old.Missing || old.Root != f.Root {
			old.Missing, old.Root = false, f.Root
			l.touch()
		}
		return
	}
	if old == nil {
		if c := l.Copies[f.ID]; c != nil {
			if _, err := os.Stat(c.Path); errors.Is(err, fs.ErrNotExist) {
				old = c // same contents, new place: it was moved
			}
		}
	}
	n := f.Copy
	if old != nil {
		n.ID, n.Added, n.Rename, n.Dir, n.Launch, n.Capsule = old.ID, old.Added, old.Rename, old.Dir, old.Launch, old.Capsule
		n.Played, n.LastPlayed, n.Hidden, n.Adult, n.Own, n.Saves = old.Played, old.LastPlayed, old.Hidden, old.Adult, old.Own, old.Saves
		if old.Dir != "" && n.Problem == "" {
			n.Targets = old.Targets // describe what is unpacked, not what replaced it
		}
	} else {
		n.Added = time.Now().Unix()
		for l.Copies[n.ID] != nil {
			n.ID += "x" // two identical releases
		}
	}
	l.Copies[n.ID] = &n
	l.touch()
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }
