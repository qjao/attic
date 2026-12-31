package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Program is one line of Windows' list of installed apps.
type Program struct{ Dir, Name, Version string }

var reSystemDir = regexp.MustCompile(`(?i)^(windows|program files( \(x86\))?|programdata|users|perflogs|recovery)$`)

func localID(dir string) string {
	sum := sha256.Sum256([]byte("local " + strings.ToLower(filepath.Clean(dir))))
	return hex.EncodeToString(sum[:8])
}

func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

// scanLocal finds the games that are installed on this computer: everything in the folder where games
// get installed, plus what was linked by hand or by an installer elsewhere. It only reads.
func (l *Library) scanLocal() {
	l.localMu.Lock()
	defer l.localMu.Unlock()
	l.mu.Lock()
	shelf, ignore := l.Settings.Shelf, l.Settings.Ignore
	var dirs []string
	picked := map[string]Copy{}
	for _, c := range l.Copies {
		if filepath.IsAbs(c.Launch) { // how the first release of Attic remembered an installed game
			picked[c.Launch] = *c
			c.Launch = ""
		}
		if c.Linked && !under(c.Path, shelf) && !within(c.Path, ignore) {
			dirs = append(dirs, c.Path)
		}
	}
	l.mu.Unlock()
	for file, c := range picked {
		if l.link(c, file) == nil {
			dirs = append(dirs, l.homeOf(file))
		}
	}

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		_, subs, err := readDir(dir)
		if err != nil {
			return
		}
		for _, s := range subs {
			switch p := filepath.Join(dir, s); {
			case reSystemDir.MatchString(s) || reLeftover.MatchString(s) || within(p, ignore):
			case depth < 2 && reContainer.MatchString(s):
				walk(p, depth+1)
			default:
				if f := inspect(dir, p); within(f.Main, ignore) {
				} else if depth < 2 && f.inside != "" {
					walk(f.inside, depth+1)
				} else {
					dirs = append(dirs, p)
				}
			}
		}
	}
	walk(shelf, 0)
	programs := installedPrograms()
	for _, d := range dirs {
		l.addLocal(d, programs, nil, "")
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	for id, c := range l.Copies {
		if c.Source != "local" || slices.Contains(dirs, c.Path) {
			continue
		}
		if c.Played > 0 || !exists(filepath.Dir(c.Path)) { // uninstalled but played, or its disk is unplugged
			c.Missing = true
		} else {
			delete(l.Copies, id)
		}
	}
	l.touch()
}

// addLocal records one installed game. from is the copy it was installed from, when that is known.
func (l *Library) addLocal(dir string, programs map[string]Program, from *Copy, launch string) {
	dir = filepath.Clean(dir)
	f := inspect(filepath.Dir(dir), dir)
	f.Source, f.Main, f.Parts, f.Extras, f.err = "local", dir, 0, nil, nil
	id := localID(dir)

	l.mu.Lock()
	for _, c := range l.Copies {
		if c.Dir != "" && samePath(c.Dir, dir) {
			l.mu.Unlock()
			return // Attic unpacked this one and already knows it
		}
	}
	var old Copy
	if c := l.Copies[id]; c != nil {
		old = *c
	}
	l.mu.Unlock()

	n := f.Copy
	if old.ID != "" && old.Rules == rules && old.Stamp == f.Stamp && from == nil {
		n = old
	} else {
		index(&f)
		n = f.Copy
		n.Rename, n.Launch, n.Known, n.KnownBy, n.Linked = old.Rename, old.Launch, old.Known, old.KnownBy, old.Linked
		n.Played, n.LastPlayed, n.Added, n.Hidden, n.Adult, n.Own, n.Saves = old.Played, old.LastPlayed, old.Added, old.Hidden, old.Adult, old.Own, old.Saves
	}
	n.ID, n.Missing = id, false
	if n.Added == 0 {
		n.Added = time.Now().Unix()
	}
	if launch != "" {
		n.Launch = launch
	}
	var prog Program
	for _, p := range programs {
		if samePath(p.Dir, dir) {
			prog = p
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	name := parseName(filepath.Base(dir))
	n.Title = name.Title
	if from != nil {
		n.Linked = true
		if from.Version != "" {
			n.Known, n.KnownBy = from.Version, "installed with Attic"
		}
		if titleKey(n.Title) != titleKey(from.title()) {
			n.Rename = from.title()
		}
	} else if n.Rename == "" {
		names := []string{n.Title, parseName(prog.Name).Title}
		if len(n.Targets) > 0 {
			b := path.Base(n.Targets[0].Path)
			names = append(names, parseName(strings.TrimSuffix(b, path.Ext(b))).Title)
		}
		n.Title = l.driveTitle(names)
	}
	switch {
	case n.Known != "":
		n.Version, n.VersionBy = n.Known, n.KnownBy
	case name.Version != "":
		n.Version, n.VersionBy = name.Version, "from its folder name"
	case strings.Trim(prog.Version, "0. ") != "":
		n.Version, n.VersionBy = strings.TrimLeft(prog.Version, "vV "), "from Windows"
	default:
		n.Version, n.VersionBy = "", ""
	}
	if from != nil {
		log.Printf("installed: %s at %s", from.title(), dir)
	}
	l.Copies[id] = &n
	l.touch()
}

// driveTitle returns the title of the drive copy that one of the names belongs to, or the first name.
func (l *Library) driveTitle(names []string) string {
	for _, tidy := range []func(string) string{titleKey, func(s string) string { return titleKey(reEdition.ReplaceAllString(s, "")) }} {
		for _, n := range names {
			if n == "" {
				continue
			}
			for _, c := range l.Copies {
				if c.Source != "local" && tidy(c.title()) == tidy(n) {
					return c.title()
				}
			}
		}
	}
	return names[0]
}

// homeOf is the folder of the game a program belongs to.
func (l *Library) homeOf(file string) string {
	l.mu.Lock()
	shelf, home := l.Settings.Shelf, ""
	for _, c := range l.Copies {
		if c.Source == "local" && under(file, c.Path) && len(c.Path) > len(home) {
			home = c.Path
		}
	}
	l.mu.Unlock()
	if home != "" {
		return home
	}
	if rel, err := filepath.Rel(shelf, file); err == nil && filepath.IsLocal(rel) {
		if parts := strings.Split(filepath.ToSlash(rel), "/"); len(parts) > 1 {
			return filepath.Join(shelf, parts[0])
		}
	}
	return filepath.Dir(file)
}

// link points a game at a program the user picked on this computer.
func (l *Library) link(c Copy, file string) error {
	if !exists(file) {
		return fmt.Errorf("%s is not there", file)
	}
	dir := l.homeOf(file)
	if c.Source == "local" && under(file, c.Path) {
		dir = c.Path
	}
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return err
	}
	from := c
	from.Version = "" // picking a program says nothing about its version
	l.addLocal(dir, installedPrograms(), &from, filepath.ToSlash(rel))
	return nil
}

// fingerprint names the largest files. An update nearly always changes one of them.
func fingerprint(es []Entry) []string {
	es = slices.DeleteFunc(slices.Clone(es), func(e Entry) bool { return !e.Mode.IsRegular() || e.Size == 0 })
	sort.Slice(es, func(i, j int) bool {
		if es[i].Size != es[j].Size {
			return es[i].Size > es[j].Size
		}
		return es[i].Name < es[j].Name
	})
	var out []string
	for _, e := range es[:min(6, len(es))] {
		out = append(out, fmt.Sprint(path.Base(e.Name), " ", e.Size))
	}
	return out
}

// Compare says how the version on this computer relates to the ones on the drive.
type Compare struct {
	State  string `json:"state"` // "latest", "older" or "unknown"; "" when there is nothing to compare
	Have   string `json:"have,omitempty"`
	By     string `json:"by,omitempty"`
	Newest string `json:"newest,omitempty"`
	Newer  string `json:"newer,omitempty"` // the drive copy to update from

	Unclear int `json:"unclear,omitempty"` // drive copies whose version is missing or of another kind
}

// scheme keeps "1.2", "build 1234" and "2025.08.08" apart, since they can't be compared with each other.
func scheme(v string) string {
	if strings.HasPrefix(v, "build ") {
		return "build"
	}
	if d := reDigits.FindString(v); len(d) == 8 || len(d) == 4 && (d[:2] == "20" || d[:2] == "19") {
		return "date"
	}
	return "number"
}

// compare expects the copies in the order games() puts them, so a ready one comes first.
func compare(copies []CopyView) Compare {
	have := copies[0]
	var drive []CopyView
	for _, c := range copies {
		if c.Source != "local" && !c.Missing && (len(c.Platform) == 0 || slices.Contains(c.Platform, hostOS)) {
			drive = append(drive, c)
		}
	}
	if !have.Ready || len(drive) == 0 {
		return Compare{}
	}
	r := Compare{State: "unknown", Have: have.Version, By: have.VersionBy}
	same := ""
	if have.Source != "local" {
		same = have.ID
	} else if len(have.Marks) >= 2 {
		for _, c := range drive {
			if slices.Equal(c.Marks, have.Marks) {
				same = c.ID
				if r.Have == "" {
					r.Have, r.By = c.Version, "same files as "+filepath.Base(c.Path)
				}
			}
		}
	}
	compared := same != ""
	for _, c := range drive {
		switch {
		case c.ID == same:
		case c.Version == "" || r.Have == "" || scheme(c.Version) != scheme(r.Have):
			r.Unclear++
			if r.Newest == "" {
				r.Newest = c.Version
			}
		case !compared || r.Newer == "" || versionLess(r.Newest, c.Version):
			r.Newest, r.Newer, compared = c.Version, c.ID, true
		}
	}
	switch {
	case r.Newer != "" && versionLess(r.Have, r.Newest):
		r.State = "older"
	case compared:
		r.State, r.Newer = "latest", ""
	}
	return r
}

// doubles marks the drive copies that do the same job as another one. Patches and add-ons don't count,
// and neither do builds for different systems.
func doubles(copies []CopyView) {
	for i := range copies {
		a := &copies[i]
		if a.Source == "local" || a.Update || a.Missing {
			continue
		}
		for j := range copies {
			b := &copies[j]
			if i == j || b.Source == "local" || b.Update || b.Missing {
				continue
			}
			if len(a.Platform) > 0 && len(b.Platform) > 0 && !slices.ContainsFunc(a.Platform, func(p string) bool { return slices.Contains(b.Platform, p) }) {
				continue
			}
			a.Double = true
			if len(a.Marks) >= 2 && slices.Equal(a.Marks, b.Marks) {
				a.Twin = filepath.Base(b.Path)
			}
			if a.Version != "" && b.Version != "" && scheme(a.Version) == scheme(b.Version) && versionLess(a.Version, b.Version) && (a.Older == "" || versionLess(a.Older, b.Version)) {
				a.Older = b.Version
			}
		}
	}
}
