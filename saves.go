package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/text/encoding/unicode"
)

// Where games keep their saves is known from the list behind the backup program Ludusavi, which comes from
// PCGamingWiki. Attic downloads the whole list, so nobody learns which games are in the library.
var savesList = "https://raw.githubusercontent.com/mtkennerly/ludusavi-manifest/refs/heads/data/data/manifest.yaml"

type listed struct {
	Files, Registry map[string]struct {
		Tags []string
		When []struct{ OS string }
	}
	Steam struct{ ID int }
	ID    struct {
		SteamExtra []int `yaml:"steamExtra"`
	}
}

// SaveMarks is what Attic remembers about the saves of a game.
type SaveMarks struct {
	Dir     string `json:"dir,omitempty"`     // picked by the user, instead of what Attic finds
	Backups string `json:"backups,omitempty"` // name of the game's folder with backups, which stays when the title changes
}

// SaveInfo is the short version for the shelf.
type SaveInfo struct {
	Count   int   `json:"count"` // files on this computer
	Size    int64 `json:"size"`
	Changed int64 `json:"changed"`
	Backups int   `json:"backups"`
}

// SavePlace is a folder with saves, or a key in the Windows registry.
type SavePlace struct {
	Dir      string `json:"dir"`
	Registry bool   `json:"registry,omitempty"`
	Count    int    `json:"count"`
	Size     int64  `json:"size"`
	Changed  int64  `json:"changed"`
	files    []string
}

type Backup struct {
	Name string `json:"name"`
	Made int64  `json:"made"`
	Size int64  `json:"size"`
}

// saver is everything needed to find the saves of one game.
type saver struct {
	title  string
	ids    []string // of its copies
	entry  *listed
	base   string // the installed or unpacked game
	picked string
	folder string // for its backups
	busy   bool
}

var (
	reNoise    = regexp.MustCompile(`(?i)(^|/)(unity|analytics|crash(es|reports?|pad|dumps?)?|logs?|cache|shadercache|gpucache|code cache)/|\.(log|dmp|tmp)$|(^|/)output_log\.txt$`)
	reSettings = regexp.MustCompile(`(?i)(settings?|config(uration)?|options|prefs|preferences|key ?_?bind(ing)?s?|controls|remaps?|imgui)[^/]*$|\.(ini|cfg|config)$`)
	reSave     = regexp.MustCompile(`(?i)sav|slot|profile|progress|checkpoint`)
	reListID   = regexp.MustCompile(`(?m)^(?:    id: |      - )(\d+)$`)
	reStore    = regexp.MustCompile(`(?i)^(steam|gog|galaxy|gog galaxy|epic|epic games|egs)$`)
	reStoreID  = regexp.MustCompile(`(?i)/steam/<storeUserId>`)
	reCommon   = regexp.MustCompile(`^<root>/(steamapps/common/[^/]+|<game>)(/|$)`)
	reUnity    = regexp.MustCompile(`^(<home>/\.config|<xdgConfig>)/unity3d/`)
)

const manyFiles = 50000

// userDirs are the folders that saves can be in, by the names they have in the list and in a backup.
var userDirs = func() []userDir {
	home, _ := os.UserHomeDir()
	if hostOS != "windows" {
		config, data := os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_DATA_HOME")
		if config == "" {
			config = filepath.Join(home, ".config")
		}
		if data == "" {
			data = filepath.Join(home, ".local", "share")
		}
		return []userDir{{"<xdgConfig>", "Config", config}, {"<xdgData>", "Data", data}, {"<home>", "Home", home}}
	}
	return []userDir{
		{"<winLocalAppDataLow>", "AppData LocalLow", filepath.Join(home, "AppData", "LocalLow")},
		{"<winLocalAppData>", "AppData Local", os.Getenv("LOCALAPPDATA")},
		{"<winAppData>", "AppData Roaming", os.Getenv("APPDATA")},
		{"<winDocuments>", "Documents", documents()},
		{"<winPublic>", "Public", os.Getenv("PUBLIC")},
		{"<winProgramData>", "ProgramData", os.Getenv("ProgramData")},
		{"<root>/userdata", "Steam", filepath.Join(os.Getenv("ProgramFiles(x86)"), "Steam", "userdata")}, // shortcut: Steam's usual folder only, ask the registry when somebody has it elsewhere
		{"<home>", "Home", home},
	}
}

type userDir struct{ mark, name, dir string }

// patterns gives the places where a game keeps saves on this system, still with their marks, and its registry keys.
func (e *listed) patterns() (files, keys []string) {
	if e == nil {
		return
	}
	for p, x := range e.Files {
		here := len(x.When) == 0 || slices.ContainsFunc(x.When, func(w struct{ OS string }) bool { return w.OS == "" || w.OS == hostOS })
		if hostOS == "windows" && reUnity.MatchString(p) { // the engine uses the same path below another folder
			p, here = reUnity.ReplaceAllString(p, "<winLocalAppDataLow>/"), true
		}
		if !here || !slices.Contains(x.Tags, "save") {
			continue
		}
		p = reCommon.ReplaceAllString(p, "<base>$2")
		p = reStoreID.ReplaceAllString(p, "/<store>/<storeUserId>") // other releases name the folder after another store
		if !strings.HasPrefix(p, "<root>") {
			p = strings.TrimSuffix(p, "/<storeUserId>") // or have no folder for the account
		}
		if i := strings.Index(p, "/**"); i >= 0 {
			p = p[:i]
		}
		files = append(files, p)
	}
	for k, x := range e.Registry {
		if slices.Contains(x.Tags, "save") && strings.HasPrefix(strings.ToUpper(k), "HKEY_CURRENT_USER/") {
			keys = append(keys, strings.ReplaceAll(k, "/", `\`))
		}
	}
	slices.Sort(files)
	slices.Sort(keys)
	return
}

// match finds what a pattern stands for. Every account and every store counts.
func match(p, base string) []string {
	at := ""
	for _, d := range append([]userDir{{"<base>", "", base}}, userDirs()...) {
		if rest, ok := strings.CutPrefix(p, d.mark); ok && d.dir != "" {
			if !strings.HasPrefix(rest, "/") { // "<winLocalAppData>Low/x" is in the list too
				first, more, _ := strings.Cut(rest, "/")
				d.dir, rest = d.dir+first, "/"+more
			}
			at, p = d.dir, strings.Trim(rest, "/")
			break
		}
	}
	if at == "" || strings.Contains(p, "..") {
		return nil
	}
	found := []string{at}
	for _, part := range strings.Split(p, "/") {
		var next []string
		for _, d := range found {
			if !strings.ContainsAny(part, "*?[<") {
				if f := filepath.Join(d, part); exists(f) {
					next = append(next, f)
				}
				continue
			}
			es, _ := os.ReadDir(d)
			for _, e := range es {
				ok := reStore.MatchString(e.Name())
				if part != "<store>" {
					ok, _ = path.Match(strings.ToLower(reAny.ReplaceAllString(part, "*")), strings.ToLower(e.Name()))
				}
				if ok || strings.EqualFold(part, e.Name()) {
					next = append(next, filepath.Join(d, e.Name()))
				}
			}
		}
		found = next
	}
	return found
}

var reAny = regexp.MustCompile(`<\w+>`)

// places looks for the saves of a game. named gives folders by title, for games that the list does not know.
func (s saver) places(named func(string) []string) (out []SavePlace) {
	whole, single := map[string]bool{}, map[string][]string{}
	files, keys := s.entry.patterns()
	if s.picked != "" {
		files, keys = nil, nil
		whole[s.picked] = true
	}
	for _, p := range files {
		for _, f := range match(p, s.base) {
			switch st, err := os.Stat(f); {
			case err != nil:
			case !st.IsDir():
				single[filepath.Dir(f)] = append(single[filepath.Dir(f)], f)
			case !s.tooBroad(f):
				whole[f] = true
			}
		}
	}
	add := func(p SavePlace, counts *regexp.Regexp) {
		real := false
		for _, f := range p.files {
			rel, _ := filepath.Rel(p.Dir, f)
			rel = filepath.ToSlash(rel)
			st, err := os.Stat(f)
			if err != nil {
				continue
			}
			real = real || !reSettings.MatchString(rel) && (counts == nil || counts.MatchString(rel))
			p.Count, p.Size, p.Changed = p.Count+1, p.Size+st.Size(), max(p.Changed, st.ModTime().Unix())
		}
		if real || s.picked != "" && p.Count > 0 {
			out = append(out, p)
		}
	}
	for d := range whole {
		if !inside(d, whole) {
			add(SavePlace{Dir: d, files: filesIn(d)}, nil)
		}
	}
	for d, fs := range single {
		if !whole[d] && !inside(d, whole) {
			slices.Sort(fs)
			add(SavePlace{Dir: d, files: slices.Compact(fs)}, nil)
		}
	}
	for _, k := range keys {
		if hasKey(k) {
			out = append(out, SavePlace{Dir: k, Registry: true, Count: 1})
		}
	}
	if len(out) == 0 && s.picked == "" && named != nil {
		for _, d := range named(s.title) {
			add(SavePlace{Dir: d, files: filesIn(d)}, reSave)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dir < out[j].Dir })
	return out
}

// tooBroad refuses folders that hold more than one game's saves. The list is written by many people.
func (s saver) tooBroad(dir string) bool {
	if s.base != "" && under(s.base, dir) {
		return true
	}
	return slices.ContainsFunc(userDirs(), func(d userDir) bool {
		return d.dir != "" && (under(d.dir, dir) || d.name != "Home" && samePath(filepath.Dir(dir), d.dir) && strings.EqualFold(filepath.Base(dir), "My Games"))
	})
}

func inside(d string, whole map[string]bool) bool {
	for up := filepath.Dir(d); up != d; d, up = up, filepath.Dir(up) {
		if whole[up] {
			return true
		}
	}
	return false
}

func filesIn(dir string) (files []string) {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if rel = filepath.ToSlash(rel); d.IsDir() {
			rel += "/"
		}
		switch noise := rel != "./" && reNoise.MatchString(rel); {
		case noise && d.IsDir():
			return filepath.SkipDir
		case !noise && d.Type().IsRegular():
			files = append(files, p)
		}
		if len(files) > manyFiles {
			return filepath.SkipAll
		}
		return nil
	})
	return files
}

// foldersByName finds save folders by the game's title, in the places that game engines use.
func foldersByName() func(string) []string {
	by := map[string][]string{}
	list := func(dir string) (sub []string) {
		_, dirs, _ := readDir(dir)
		for _, d := range dirs {
			sub = append(sub, filepath.Join(dir, d))
		}
		return
	}
	for _, d := range userDirs() {
		if d.dir == "" {
			continue
		}
		dirs := list(d.dir)
		switch d.name {
		case "AppData LocalLow": // <maker>/<game>
			for _, m := range dirs {
				dirs = append(dirs, list(m)...)
			}
		case "Documents":
			dirs = append(dirs, list(filepath.Join(d.dir, "My Games"))...)
		case "Home":
			dirs = list(filepath.Join(d.dir, "Saved Games"))
		case "AppData Local", "AppData Roaming", "Config", "Data":
		default:
			continue
		}
		for _, p := range dirs {
			k := titleKey(filepath.Base(p))
			by[k] = append(by[k], p)
		}
	}
	return func(title string) []string { return by[titleKey(title)] }
}

// readSavesList picks the wanted games out of the list. Most of its 18 MB is about other games.
func readSavesList(b []byte, ids map[int]bool, titles map[string]bool) map[string]*listed {
	out := map[string]*listed{}
	for len(b) > 0 {
		end := 0
		for { // a game reaches to the next line that is not indented
			n := bytes.IndexByte(b[end:], '\n')
			if n < 0 {
				end = len(b)
				break
			}
			if end += n + 1; end == len(b) || b[end] != ' ' {
				break
			}
		}
		block := b[:end]
		b = b[end:]
		line, _, _ := bytes.Cut(block, []byte("\n"))
		key := titleKey(string(line))
		wanted := titles[key]
		for _, m := range reListID.FindAllSubmatch(block, -1) {
			id, _ := strconv.Atoi(string(m[1]))
			wanted = wanted || ids[id]
		}
		if !wanted || key == "" {
			continue
		}
		var x map[string]*listed
		if err := yaml.Unmarshal(block, &x); err != nil {
			log.Printf("list of saves, %s: %v", line, err)
			continue
		}
		for _, e := range x {
			if e == nil {
				continue
			}
			for _, id := range append(e.ID.SteamExtra, e.Steam.ID) {
				if k := fmt.Sprint("steam ", id); id != 0 && (out[k] == nil || id == e.Steam.ID) {
					out[k] = e
				}
			}
			if old := out[key]; old == nil || len(old.Files) == 0 {
				out[key] = e
			}
		}
	}
	return out
}

// getSavesList downloads the list when it is missing or a week old.
func (l *Library) getSavesList() []byte {
	file := filepath.Join(l.data, "saves.yaml")
	if st, err := os.Stat(file); (err != nil || time.Since(st.ModTime()) > 7*24*time.Hour) && time.Since(l.listTried) > time.Hour {
		l.listTried = time.Now()
		err := func() error {
			r, err := (&http.Client{Timeout: 2 * time.Minute}).Get(savesList)
			if err != nil {
				return err
			}
			defer r.Body.Close()
			b, err := io.ReadAll(io.LimitReader(r.Body, 200<<20))
			if err != nil {
				return err
			}
			if r.StatusCode != 200 || !bytes.Contains(b, []byte("\n  files:\n")) {
				return fmt.Errorf("unexpected answer: %s, %d bytes", r.Status, len(b))
			}
			if err := os.WriteFile(file+".tmp", b, 0o644); err != nil {
				return err
			}
			return os.Rename(file+".tmp", file)
		}()
		if err != nil {
			log.Printf("list of saves: %v", err)
		}
	}
	b, _ := os.ReadFile(file)
	return b
}

// saver collects what is known about a game. The caller holds the lock.
func (l *Library) saver(g *Game) saver {
	s := saver{title: g.Title, folder: safeDir(g.Title)}
	if m := g.Meta; m != nil && m.Store == "" && m.AppID != 0 && !m.Near {
		s.entry = l.listed[fmt.Sprint("steam ", m.AppID)]
	}
	for _, c := range g.Copies {
		s.ids = append(s.ids, c.ID)
		s.busy = s.busy || c.Running
		if s.base == "" && c.Ready {
			if s.base = c.Dir; s.base == "" {
				s.base = c.Path
			}
		}
		if e := l.listed[c.Key]; s.entry == nil || len(s.entry.Files)+len(s.entry.Registry) == 0 && e != nil {
			s.entry = e
		}
	}
	if m := g.Meta; m != nil && m.Name != "" && !m.Near && s.entry == nil {
		s.entry = l.listed[titleKey(m.Name)]
	}
	if g.marks != nil {
		s.picked = g.marks.Dir
		if g.marks.Backups != "" {
			s.folder = g.marks.Backups
		}
	}
	return s
}

func (l *Library) saverOf(id string) (saver, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, g := range l.games() {
		if slices.ContainsFunc(g.Copies, func(c CopyView) bool { return c.ID == id }) {
			return l.saver(g), nil
		}
	}
	return saver{}, errors.New("this game is no longer in the library")
}

// lookForSaves asks for a new look at the saves, soon.
func (l *Library) lookForSaves() {
	select {
	case l.saveWake <- struct{}{}:
	default:
	}
}

func (l *Library) findSaves() {
	l.mu.Lock()
	ids, titles := map[int]bool{}, map[string]bool{}
	for _, m := range l.Meta {
		titles[titleKey(m.Name)] = true
		if m.AppID != 0 && m.Store == "" {
			ids[m.AppID] = true
		}
	}
	for _, c := range l.Copies {
		titles[titleKey(c.title())] = true
	}
	l.mu.Unlock()
	list := readSavesList(l.getSavesList(), ids, titles)

	l.mu.Lock()
	l.listed = list
	var all []saver
	for _, g := range l.games() {
		all = append(all, l.saver(g))
	}
	backups := l.Settings.Backups
	l.mu.Unlock()
	named := foldersByName()
	kept := map[string]bool{}
	_, dirs, _ := readDir(backups)
	for _, d := range dirs {
		kept[d] = true
	}
	found := map[string]*SaveInfo{}
	for _, s := range all {
		var x SaveInfo
		for _, p := range s.places(named) {
			x.Count, x.Size, x.Changed = x.Count+p.Count, x.Size+p.Size, max(x.Changed, p.Changed)
		}
		if kept[s.folder] {
			x.Backups = len(backupsIn(filepath.Join(backups, s.folder)))
		}
		if x != (SaveInfo{}) {
			for _, id := range s.ids {
				found[id] = &x
			}
		}
	}
	l.mu.Lock()
	if !reflect.DeepEqual(found, l.saves) {
		l.saves = found
		l.touch()
	}
	l.mu.Unlock()
}

// usualBackups is not inside Documents, because that one is often copied to the cloud.
func usualBackups() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Attic Saves")
}

func backupsIn(dir string) (out []Backup) {
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if st, err := e.Info(); err == nil && st.Mode().IsRegular() && strings.HasSuffix(e.Name(), ".zip") {
			out = append(out, Backup{e.Name(), st.ModTime().Unix(), st.Size()})
		}
	}
	slices.Reverse(out) // their names start with the date
	return out
}

// dirs gives the folders with what a backup calls them. Longer paths come first, because some are inside others.
func (s saver) dirs() []userDir {
	all := append([]userDir{{"", "Game folder", s.base}, {"", "Save folder", s.picked}}, userDirs()...)
	all = slices.DeleteFunc(all, func(d userDir) bool { return d.dir == "" })
	sort.SliceStable(all, func(i, j int) bool { return len(all[i].dir) > len(all[j].dir) })
	return all
}

var errNoSaves = errors.New("Attic knows no saves of this game on this computer")

// backup copies the saves of a game to a new zip file. made is false when the newest one has the same files.
func (l *Library) backup(id string) (made bool, err error) {
	s, err := l.saverOf(id)
	if err != nil {
		return false, err
	}
	places := s.places(foldersByName())
	if len(places) == 0 {
		return false, errNoSaves
	}
	l.mu.Lock()
	root := l.Settings.Backups
	l.mu.Unlock()
	dir := filepath.Join(root, s.folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}

	files, keys, dirs := map[string]string{}, map[string][]byte{}, s.dirs() // files and keys by their names in the zip
	for _, p := range places {
		if p.Registry {
			b, err := exportKey(p.Dir)
			if err != nil {
				return false, fmt.Errorf("could not read %s: %w", p.Dir, err)
			}
			keys["Registry/"+strings.ReplaceAll(p.Dir, `\`, "/")+".reg"] = b
			continue
		}
		if len(p.files) > manyFiles {
			return false, fmt.Errorf("%s has more than %d files, which does not look like saves", p.Dir, manyFiles)
		}
		for _, f := range p.files {
			i := slices.IndexFunc(dirs, func(d userDir) bool { return under(f, d.dir) })
			if i < 0 {
				return false, fmt.Errorf("%s is outside your folders", f)
			}
			rel, _ := filepath.Rel(dirs[i].dir, f)
			files[dirs[i].name+"/"+filepath.ToSlash(rel)] = f
		}
	}
	l.mark(s.ids, func(m *SaveMarks) { m.Backups = s.folder })
	old := backupsIn(dir)
	if len(old) > 0 && sameBackup(filepath.Join(dir, old[0].Name), files, keys) {
		return false, nil
	}

	out := ""
	for out == "" || exists(out) { // two backups in one second
		if out != "" {
			time.Sleep(200 * time.Millisecond)
		}
		out = filepath.Join(dir, time.Now().Format("2006-01-02 15.04.05")+".zip")
	}
	tmp := out + ".tmp"
	defer os.Remove(tmp)
	f, err := os.Create(tmp)
	if err != nil {
		return false, err
	}
	z := zip.NewWriter(f)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err = addToZip(z, files[name], name); err != nil {
			break
		}
	}
	for _, name := range slices.Sorted(maps.Keys(keys)) {
		if err != nil {
			break
		}
		var w io.Writer
		if w, err = z.Create(name); err == nil {
			_, err = w.Write(keys[name])
		}
	}
	if err := errors.Join(err, z.Close(), f.Sync(), f.Close()); err != nil {
		return false, err
	}
	n := 0
	err = walkZip(tmp, func(e Entry, open func() (io.ReadCloser, error)) error { // read it back: a damaged backup is worse than none
		n++
		_, err := copyChecked(io.Discard, e, open)
		return err
	})
	if err == nil && n != len(files)+len(keys) {
		err = fmt.Errorf("kept %d of %d files", n, len(files)+len(keys))
	}
	if err != nil {
		return false, err
	}
	return true, rename(tmp, out)
}

func sameBackup(file string, files map[string]string, keys map[string][]byte) bool {
	z, err := zip.OpenReader(file)
	if err != nil {
		return false
	}
	defer z.Close()
	if len(z.File) != len(files)+len(keys) {
		return false
	}
	for _, f := range z.File {
		if b, ok := keys[f.Name]; ok {
			r, err := f.Open()
			if err != nil {
				return false
			}
			old, err := io.ReadAll(r)
			r.Close()
			if err != nil || !bytes.Equal(old, b) {
				return false
			}
			continue
		}
		st, err := os.Stat(files[f.Name])
		if err != nil || uint64(st.Size()) != f.UncompressedSize64 || st.ModTime().Unix() != f.Modified.Unix() {
			return false
		}
	}
	return true
}

// mark changes what Attic remembers about the saves of a game, for all its copies.
func (l *Library) mark(ids []string, change func(*SaveMarks)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		if c := l.Copies[id]; c != nil {
			var m SaveMarks
			if c.Saves != nil {
				m = *c.Saves
			}
			change(&m)
			if c.Saves = &m; m == (SaveMarks{}) {
				c.Saves = nil
			}
		}
	}
	l.touch()
}

// putBack replaces the saves of a game with those of a backup. What is there now is backed up first.
func (l *Library) putBack(id, name string) error {
	s, err := l.saverOf(id)
	if err != nil {
		return err
	}
	if s.busy {
		return fmt.Errorf("close %s first", s.title)
	}
	if name != filepath.Base(name) || !strings.HasSuffix(name, ".zip") {
		return errors.New("this is not a backup")
	}
	l.mu.Lock()
	file := filepath.Join(l.Settings.Backups, s.folder, name)
	l.mu.Unlock()
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	_, known := s.entry.patterns()
	to, dirs := make([]string, len(z.File)), s.dirs() // to is empty for registry keys
	for i, f := range z.File {
		first, rest, _ := strings.Cut(f.Name, "/")
		if first == "Registry" {
			if key := strings.ReplaceAll(strings.TrimSuffix(rest, ".reg"), "/", `\`); !slices.Contains(known, key) {
				return fmt.Errorf("the backup has a registry key that does not belong to this game: %s", key)
			}
			continue
		}
		j := slices.IndexFunc(dirs, func(d userDir) bool { return d.name == first })
		if j < 0 {
			return fmt.Errorf("this backup has files from the game’s “%s”, which Attic can't find now. Install the game or choose its save folder first", first)
		}
		if !filepath.IsLocal(filepath.FromSlash(rest)) {
			return errors.New("this backup has a file with a bad name")
		}
		to[i] = filepath.Join(dirs[j].dir, filepath.FromSlash(rest))
	}
	now := s.places(foldersByName())
	if len(now) > 0 {
		if _, err := l.backup(id); err != nil {
			return fmt.Errorf("nothing was changed, because the saves of today could not be backed up: %w", err)
		}
	}
	back := map[string]bool{}
	for i, f := range z.File {
		if err := putFile(f, to[i], known); err != nil {
			return fmt.Errorf("could not put back %s: %w. The newest backup has the saves from before", f.Name, err)
		}
		back[strings.ToLower(to[i])] = true
	}
	for _, p := range now {
		for _, f := range p.files { // newer saves would win over the ones that were put back
			if !back[strings.ToLower(f)] {
				err = errors.Join(err, os.Remove(f))
			}
		}
	}
	return err
}

func putFile(f *zip.File, to string, known []string) error {
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	if to == "" {
		b, err := io.ReadAll(io.LimitReader(r, 100<<20))
		if err != nil {
			return err
		}
		return importKey(b, known)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	tmp := to + ".attic.tmp"
	defer os.Remove(tmp)
	w, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, r) // the zip reader checks the sum
	if err := errors.Join(err, w.Close()); err != nil {
		return err
	}
	os.Chtimes(tmp, time.Time{}, f.Modified) // some games show the date
	return os.Rename(tmp, to)
}

// onlyKeys checks that a .reg file changes nothing but the keys of its game.
func onlyKeys(b []byte, known []string) error {
	t, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder().Bytes(b)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(t), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[") {
			continue
		}
		key := strings.ToLower(strings.Trim(line, "[]"))
		if !slices.ContainsFunc(known, func(k string) bool {
			k = strings.ToLower(k)
			return key == k || strings.HasPrefix(key, k+`\`)
		}) {
			return fmt.Errorf("the backup would change %s", line)
		}
	}
	return nil
}

// backUp makes backups of several games, one after another, and says what came of it.
func (l *Library) backUp(ids []string) (map[string]any, error) {
	l.mu.Lock()
	if l.saving.Active {
		l.mu.Unlock()
		return nil, errors.New("Attic is still working on other saves")
	}
	l.saving = Progress{Active: true, Total: len(ids)}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.saving = Progress{}
		l.mu.Unlock()
		l.lookForSaves()
	}()
	made, same, failed := 0, 0, []string{}
	for _, id := range ids {
		switch ok, err := l.backup(id); {
		case err != nil:
			log.Printf("backup of saves: %v", err)
			title := ""
			if s, bad := l.saverOf(id); bad == nil {
				title = s.title + ": "
			}
			failed = append(failed, title+err.Error())
		case ok:
			made++
		default:
			same++
		}
		l.mu.Lock()
		l.saving.Done++
		l.mu.Unlock()
	}
	return map[string]any{"made": made, "same": same, "failed": failed}, nil
}

// pickSaves sets the folder with the saves of a game by hand. An empty one lets Attic look for it again.
func (l *Library) pickSaves(id, dir string) error {
	s, err := l.saverOf(id)
	if err != nil {
		return err
	}
	if dir != "" {
		if dir = filepath.Clean(dir); !filepath.IsAbs(dir) || !exists(dir) {
			return fmt.Errorf("%s is not there", dir)
		}
		if s.tooBroad(dir) {
			return fmt.Errorf("%s holds more than the saves of this game. Choose a folder inside it", dir)
		}
	}
	l.mark(s.ids, func(m *SaveMarks) { m.Dir = dir })
	l.lookForSaves()
	return nil
}

// savesOf describes the saves of a game for its page.
func (l *Library) savesOf(id string) (map[string]any, error) {
	s, err := l.saverOf(id)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	dir := filepath.Join(l.Settings.Backups, s.folder)
	l.mu.Unlock()
	return map[string]any{"places": append([]SavePlace{}, s.places(foldersByName())...), "picked": s.picked, "backups": append([]Backup{}, backupsIn(dir)...), "dir": dir}, nil
}

// openSaves shows a folder with saves, or the one with the backups when dir is empty.
func (l *Library) openSaves(id, dir string) error {
	s, err := l.saverOf(id)
	if err != nil {
		return err
	}
	if dir == "" {
		l.mu.Lock()
		dir = filepath.Join(l.Settings.Backups, s.folder)
		l.mu.Unlock()
	} else if !slices.ContainsFunc(s.places(foldersByName()), func(p SavePlace) bool { return p.Dir == dir && !p.Registry }) {
		return fmt.Errorf("%s has no saves of this game", dir)
	}
	if !exists(dir) {
		return fmt.Errorf("%s is not there", dir)
	}
	return openPath(dir)
}
