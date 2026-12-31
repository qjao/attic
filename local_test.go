package main

import (
	"os"
	"path/filepath"
	"testing"
)

func gameFiles(t *testing.T, dir, exe string, build int) {
	t.Helper()
	write(t, filepath.Join(dir, exe), []byte("MZ game"))
	write(t, filepath.Join(dir, "data", "a.pak"), make([]byte, 9000+build))
	write(t, filepath.Join(dir, "data", "b.pak"), make([]byte, 7000))
	write(t, filepath.Join(dir, "unins000.exe"), []byte("MZ"))
}

func game(t *testing.T, l *Library, title string) *Game {
	t.Helper()
	for _, g := range l.games() {
		if g.Title == title {
			return g
		}
	}
	t.Fatalf("no game called %s", title)
	return nil
}

func TestInstalledGames(t *testing.T) {
	defer func(h string) { hostOS = h }(hostOS)
	hostOS = "windows"
	drive, pc := t.TempDir(), t.TempDir()
	gameFiles(t, drive+"/Alpha.Game.v1.2.Windows", "alpha.exe", 2)
	gameFiles(t, drive+"/Alpha.Game.v1.3.Windows", "alpha.exe", 3)
	write(t, drive+"/Beta.Game.v2.0-TAG9X/setup.exe", []byte("MZ"))
	write(t, drive+"/Gardeners.Oath.Test-TAG9X/setup.exe", []byte("MZ"))
	write(t, drive+"/gamma_quest_1.5_(64bit)_(12345)/setup.exe", []byte("MZ"))

	gameFiles(t, pc+"/Alpha Game", "alpha.exe", 2)    // same files as 1.2, no version anywhere
	gameFiles(t, pc+"/Beta Game v2.0", "beta.exe", 0) // version in the folder name
	gameFiles(t, pc+"/GO Test", "Gardeners Oath Test.exe", 0)
	gameFiles(t, pc+"/GQ", "gq.exe", 0) // nothing connects this to Gamma Quest
	gameFiles(t, pc+"/Only Here", "x.exe", 0)
	os.MkdirAll(pc+"/Empty Folder", 0o755)
	before := hashTree(t, drive) + hashTree(t, pc)

	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.Settings = Settings{Roots: []string{drive}, Shelf: pc}
	go l.worker()
	scanNow(l)

	a := game(t, l, "Alpha Game")
	if len(a.Copies) != 3 || !a.Copies[0].Ready || a.Copies[0].Source != "local" || a.Copies[0].Target != "alpha.exe" {
		t.Fatalf("alpha: %+v", a.Copies)
	}
	if c := a.Compare; c.State != "older" || c.Have != "1.2" || c.Newest != "1.3" || l.Copies[c.Newer] == nil {
		t.Errorf("alpha: %+v", c)
	}
	if c := game(t, l, "Beta Game").Compare; c.State != "latest" || c.Have != "2.0" {
		t.Errorf("beta: %+v", c)
	}
	if g := game(t, l, "Gardeners Oath Test"); len(g.Copies) != 2 || g.Compare.State != "unknown" {
		t.Errorf("matched by its program's name: %+v", g)
	}
	if g := game(t, l, "Only Here"); len(g.Copies) != 1 || !g.Copies[0].Ready || g.Compare.State != "" {
		t.Errorf("only here: %+v", g)
	}
	if g := game(t, l, "Empty Folder"); g.Copies[0].Ready {
		t.Error("an empty folder is not playable")
	}

	// Renaming in Attic joins what could not be matched.
	name := "Gamma Quest"
	if err := l.edit(request{ID: game(t, l, "GQ").Copies[0].ID, Title: &name}); err != nil {
		t.Fatal(err)
	}
	scanNow(l)
	if g := game(t, l, name); len(g.Copies) != 2 || !g.Copies[0].Ready {
		t.Errorf("gamma: %+v", g)
	}

	id := a.Copies[0].ID
	typed := "v1.3"
	if err := l.edit(request{ID: id, Version: &typed}); err != nil {
		t.Fatal(err)
	}
	scanNow(l)
	if c := game(t, l, "Alpha Game").Compare; c.State != "latest" || c.By != "set by you" {
		t.Errorf("typed version: %+v", c)
	}
	if err := l.enqueue("pack", id, false); err == nil {
		t.Error("Attic must never remove a game it did not unpack")
	}
	if hashTree(t, drive)+hashTree(t, pc) != before {
		t.Error("scanning changed a folder")
	}

	// Picking a program by hand records its whole game folder.
	exe := pc + "/Beta Game v2.0/beta.exe"
	if err := l.edit(request{ID: game(t, l, "Beta Game").Copies[1].ID, Launch: &exe}); err != nil {
		t.Fatal(err)
	}
	if g := game(t, l, "Beta Game"); len(g.Copies) != 2 || g.Copies[0].Launch != "beta.exe" || g.Compare.State != "latest" {
		t.Errorf("picked: %+v", g)
	}

	// Uninstalling keeps the play time.
	l.Copies[id].Played = 90
	os.RemoveAll(pc + "/Alpha Game")
	os.RemoveAll(pc + "/Only Here")
	scanNow(l)
	if g := game(t, l, "Alpha Game"); g.Played != 90 || len(g.Copies) != 2 || g.Copies[0].Ready {
		t.Errorf("after uninstalling: %+v", g)
	}
	if l.Copies[localID(filepath.Join(pc, "Only Here"))] != nil {
		t.Error("an uninstalled game is still listed")
	}
}

func TestCompare(t *testing.T) {
	defer func(h string) { hostOS = h }(hostOS)
	hostOS = "windows"
	pc := func(v string) CopyView {
		return CopyView{Ready: true, Copy: Copy{ID: "pc", Source: "local", Version: v}}
	}
	dr := func(id, v string, os ...string) CopyView {
		return CopyView{Copy: Copy{ID: id, Source: "folder", Version: v, Platform: os}}
	}
	for i, c := range []struct {
		copies  []CopyView
		state   string
		newest  string
		unclear int
	}{
		{[]CopyView{pc("1.9"), dr("a", "1.10"), dr("b", "1.2")}, "older", "1.10", 0},
		{[]CopyView{pc("1.0.0.0"), dr("a", "1.0")}, "latest", "1.0", 0},
		{[]CopyView{pc("1.4"), dr("a", "1.3")}, "latest", "1.3", 0},
		{[]CopyView{pc("1.4"), dr("a", "build 12345")}, "unknown", "build 12345", 1},
		{[]CopyView{pc("1.4"), dr("a", "20250101")}, "unknown", "20250101", 1},
		{[]CopyView{pc("1.4"), dr("a", "1.4"), dr("b", "")}, "latest", "1.4", 1},
		{[]CopyView{pc(""), dr("a", "1.4")}, "unknown", "1.4", 1},
		{[]CopyView{pc("1.4"), dr("a", "")}, "unknown", "", 1},
		{[]CopyView{pc("1.4"), dr("a", "1.9", "linux"), dr("b", "1.4", "windows")}, "latest", "1.4", 0},
		{[]CopyView{pc("1.4")}, "", "", 0},
		{[]CopyView{dr("a", "1.4")}, "", "", 0},
	} {
		r := compare(c.copies)
		if r.State != c.state || r.Newest != c.newest || r.Unclear != c.unclear {
			t.Errorf("%d: %+v", i, r)
		}
		if (r.State == "older") != (r.Newer != "") {
			t.Errorf("%d: %+v", i, r)
		}
	}
}

func TestSteamJoinsSpellings(t *testing.T) {
	l, _ := openLibrary(t.TempDir())
	l.Copies["a"] = &Copy{ID: "a", Title: "GO Mirage"}
	l.Copies["b"] = &Copy{ID: "b", Title: "Gardeners Oath Mirage"}
	l.Copies["c"] = &Copy{ID: "c", Title: "Close Name"}
	l.Meta["gomirage"] = &Meta{AppID: 7, Name: "Gardener's Oath Mirage"}
	l.Meta["gardenersoathmirage"] = &Meta{AppID: 7, Name: "Gardener's Oath Mirage"}
	l.Meta["closename"] = &Meta{AppID: 7, Name: "Gardener's Oath Mirage", Near: true}
	if g := l.games(); len(g) != 2 || len(game(t, l, "Gardener's Oath Mirage").Copies) != 2 {
		t.Errorf("%+v", g)
	}
}

func TestInstalledProgram(t *testing.T) {
	defer func(h string) { hostOS = h }(hostOS)
	hostOS = "windows"
	pc := t.TempDir()
	at := func(dir, name string) Program {
		gameFiles(t, pc+"/"+dir, "game.exe", 0)
		return Program{Dir: filepath.Join(pc, dir), Name: name}
	}
	moss, fern, store := at("Moss Rally", "Moss Rally version 1.2"), at("Fern Hollow", "Fern Hollow"), at("Some Store", "Some Store")
	odd, tools := at("MR2", "MR2"), Program{Dir: pc + "/Runtime", Name: "Runtime"}
	write(t, tools.Dir+"/readme.txt", nil)
	others := map[string]bool{"mossrally": true, "fernhollow": true}
	for _, x := range []struct {
		what         string
		before, now  []Program
		ended, guess bool
		want         Program
	}{
		{"nothing new", []Program{fern}, []Program{fern}, true, true, Program{}},
		{"its own name, while others install", nil, []Program{store, fern, moss}, false, false, moss},
		{"another game", nil, []Program{fern}, true, true, Program{}},
		{"an unknown name, too early", nil, []Program{odd}, false, false, Program{}},
		{"an unknown name", nil, []Program{odd, tools, fern}, true, true, odd},
		{"two unknown names", nil, []Program{odd, store}, true, true, Program{}},
		{"over an older copy, not done", []Program{moss}, []Program{moss}, false, false, Program{}},
		{"over an older copy", []Program{moss}, []Program{moss}, true, true, moss},
	} {
		list := func(ps []Program) map[string]Program {
			m := map[string]Program{}
			for _, p := range ps {
				m[p.Name] = p
			}
			return m
		}
		if p, ok := installed("Moss Rally", list(x.before), list(x.now), others, x.ended, x.guess); ok != (x.want.Dir != "") || ok && p != x.want {
			t.Errorf("%s: %v %v", x.what, p, ok)
		}
	}
}

// Up to version 1.3, a game that waited for its installer took the next program that anything installed.
func TestDropWrongLinks(t *testing.T) {
	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shelf := t.TempDir()
	l.Settings.Shelf, l.Matching = shelf, 2
	l.Copies = map[string]*Copy{
		"moss":  {ID: "moss", Source: "folder", Title: "Moss Rally"},
		"fern":  {ID: "fern", Source: "archive", Title: "Fern Hollow"},
		"taken": {ID: "taken", Source: "local", Path: filepath.Join(shelf, "Fern Hollow"), Title: "Fern Hollow", Rename: "Moss Rally", Linked: true},
		"store": {ID: "store", Source: "local", Path: filepath.Join(t.TempDir(), "Some Store"), Title: "Some Store", Rename: "Moss Rally", Linked: true},
		"hand":  {ID: "hand", Source: "local", Path: filepath.Join(t.TempDir(), "MR2"), Title: "MR2", Rename: "Moss Rally", Linked: true, Launch: "mr2.exe"},
		"odd":   {ID: "odd", Source: "local", Path: filepath.Join(shelf, "MR"), Title: "MR", Rename: "Moss Rally", Linked: true},
	}
	l.touch()
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	if l, err = openLibrary(l.data); err != nil {
		t.Fatal(err)
	}
	if c := l.Copies; len(c) != 5 || c["store"] != nil || c["taken"].title() != "Fern Hollow" || c["hand"].title() != "Moss Rally" || c["odd"].title() != "Moss Rally" {
		t.Errorf("%+v %+v", c["taken"], c)
	}
}
