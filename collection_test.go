package main

import (
	"bytes"
	"io"
	"math/rand"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"testing"
	"time"
)

func paths(root string) (out []string) {
	discover(root, root, 0, nil, func(f found) {
		rel, _ := filepath.Rel(root, f.Path)
		out = append(out, filepath.ToSlash(rel))
	})
	sort.Strings(out)
	return
}

func TestFolderWithSeveralGames(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{
		// Several games, each in its own folder.
		"Frogs/Hidden.Frogs.in.Rome-TAG/tag-hidden.frogs.in.rome.rar", "Frogs/101 Frogs Hidden in Oslo v1.0/x.7z", "Frogs/Ever Met A Frog 2/y.zip",
		// Several games as loose archives.
		"Shorts/Frog Tale v1.zip", "Shorts/Moon Diver.7z", "Shorts/Rust Belt v0.3.rar",
		// One game in pieces.
		"Cut Game-TAG/cutgam01.zip", "Cut Game-TAG/cutgam02.zip", "Cut Game-TAG/cutgam03.zip",
		"Lettered-TAG/v-letaa.zip", "Lettered-TAG/v-letab.zip", "Lettered-TAG/v-letac.zip",
		"Store Game/setup_store_game_1.2.exe", "Store Game/dlc/setup_store_game_hats_1.2.exe",
		"Patched Game/Game/pg.7z", "Patched Game/Update v1.1/pu.7z", "Patched Game/Soundtrack/ost.zip",
		"Two Builds/Two Builds v1.0/a.zip", "Two Builds/Two Builds v1.1/b.zip",
	} {
		write(t, filepath.Join(root, filepath.FromSlash(p)), []byte("x"))
	}
	want := []string{
		"Cut Game-TAG", "Frogs/101 Frogs Hidden in Oslo v1.0", "Frogs/Ever Met A Frog 2", "Frogs/Hidden.Frogs.in.Rome-TAG", "Lettered-TAG", "Patched Game",
		"Shorts/Frog Tale v1.zip", "Shorts/Moon Diver.7z", "Shorts/Rust Belt v0.3.rar", "Store Game", "Two Builds",
	}
	if got := paths(root); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A folder of games on this computer is taken apart in the same way.
func TestLocalFolderWithSeveralGames(t *testing.T) {
	l := newLibrary(t, t.TempDir())
	for _, g := range []string{"Isle One", "Isle Two v2", "Isle Three"} {
		gameFiles(t, filepath.Join(l.Settings.Shelf, "Isles", g), "Isle.exe", 1)
	}
	gameFiles(t, filepath.Join(l.Settings.Shelf, "Lone Game"), "Lone.exe", 1)
	scanNow(l)
	for _, title := range []string{"Isle One", "Isle Two", "Isle Three", "Lone Game"} {
		if g := game(t, l, title); g == nil || !g.Copies[0].Ready {
			t.Errorf("%s is not ready", title)
		}
	}
	if len(l.games()) != 4 {
		t.Errorf("%d games", len(l.games()))
	}
}

func TestClassifyPicksTheGame(t *testing.T) {
	for _, c := range []struct {
		title, kind, first string
		files              []Entry
	}{
		{"Silver Fern", "installer", "Setup.exe", []Entry{{Name: "Data_00.KK", Size: 1 << 30}, {Name: "Setup.exe", Size: 8 << 20}, {Name: "Verify.exe", Size: 2 << 20}}},
		{"Mugtail", "installer", "setup_mugtail_1.3.9_(71234).exe", []Entry{{Name: "setup_mugtail_-_the_last_long_supper_1.3.9_(71234).exe", Size: 1 << 20}, {Name: "setup_mugtail_1.3.9_(71234).exe", Size: 1 << 20}}},
		{"Red Bells", "installer", "red_bells_1_26_0_71235.sh", []Entry{{Name: "red_bells_1_26_0_71235.sh", Size: 1 << 30}, {Name: "red_bells_quiet_hills_1_26_0_71235.sh", Size: 1 << 20}}},
		{"Return of the Gentle Comet", "portable", "Windows/Kites.exe", []Entry{{Name: "RapidCRC.exe", Size: 1 << 20}, {Name: "Windows/Kites.exe", Size: 1 << 20}}},
	} {
		if got := classify(c.files, c.title); got.Kind != c.kind || got.Targets[0].Path != c.first {
			t.Errorf("%s: %s %v", c.title, got.Kind, got.Targets)
		}
	}
}

func TestDoubles(t *testing.T) {
	mk := func(path, version, platform string, marks ...string) CopyView {
		return CopyView{Copy: Copy{ID: path, Path: path, Source: "archive", Version: version, Platform: []string{platform}, Marks: marks}}
	}
	c := []CopyView{mk("new", "1.10", "windows", "a 1", "b 2"), mk("old", "1.9", "windows", "a 1", "b 3"), mk("same", "", "windows", "a 1", "b 2"), mk("linux", "1.9", "linux")}
	patch := mk("patch", "1.11", "windows")
	patch.Update = true
	c = append(c, patch)
	doubles(c)
	if !c[0].Double || c[0].Older != "" || c[0].Twin != "same" || !c[1].Double || c[1].Older != "1.10" || c[2].Twin != "new" || c[3].Double || c[4].Double {
		t.Errorf("%+v", c)
	}
}

// Listing a solid archive must not unpack it: over a network that takes minutes.
func TestListSolidRar(t *testing.T) {
	if _, err := exec.LookPath("rar"); err != nil {
		t.Skip("no rar")
	}
	dir := t.TempDir()
	r := rand.New(rand.NewSource(2))
	for _, n := range []string{"a.bin", "b.bin", "sub/c.bin", "Game.exe"} {
		b := make([]byte, 8<<20)
		r.Read(b)
		write(t, filepath.Join(dir, "src", n), b)
	}
	run(t, dir, "rar", "a", "-s", "-m1", "-v5m", "x.rar", "src")
	first := filepath.Join(dir, "x.part1.rar")
	if !exists(first) {
		first = filepath.Join(dir, "x.part01.rar")
	}
	var listed, walked bytes.Buffer
	start := time.Now()
	if partial, err := listSource(first, time.Minute, func(e Entry) { listed.WriteString(e.Name + "|") }); err != nil || partial {
		t.Fatal(partial, err)
	}
	quick := time.Since(start)
	start = time.Now()
	if err := walkSource(first, func(e Entry, _ func() (io.ReadCloser, error)) error { walked.WriteString(e.Name + "|"); return nil }); err != nil {
		t.Fatal(err)
	}
	if slow := time.Since(start); listed.String() != walked.String() || quick*5 > slow {
		t.Errorf("listed %s in %v, walked %s in %v", &listed, quick, &walked, slow)
	}
}

// Folders on the drive can be added and removed at any time, also while Attic is reading.
func TestSeveralFoldersOnTheDrive(t *testing.T) {
	top := t.TempDir()
	a, b := filepath.Join(top, "a"), filepath.Join(top, "b")
	for _, g := range []string{"One", "Two"} {
		gameFiles(t, filepath.Join(a, "Game "+g+" v1"), g+".exe", 1)
	}
	gameFiles(t, filepath.Join(b, "Game Two v2"), "Two.exe", 1)
	l := newLibrary(t, a)
	wait := func() {
		for busy := true; busy; time.Sleep(5 * time.Millisecond) {
			l.mu.Lock()
			busy = l.scan.Active
			l.mu.Unlock()
		}
	}
	set := func(roots ...string) error {
		defer wait()
		return l.configure(&Settings{Roots: roots, Shelf: l.Settings.Shelf})
	}
	count := func() (games, copies int) {
		for _, g := range l.games() {
			games++
			copies += len(g.Copies)
		}
		return
	}
	check := func(when string, games, copies int) {
		t.Helper()
		if g, c := count(); g != games || c != copies {
			t.Errorf("%s: %d games, %d copies, want %d and %d", when, g, c, games, copies)
		}
	}
	check("one folder", 2, 2)

	// b is added while a scan of a is under way: that scan has to be followed by another.
	l.scan.Active = true
	if err := l.configure(&Settings{Roots: []string{a, b}, Shelf: l.Settings.Shelf}); err != nil {
		t.Fatal(err)
	}
	l.runScan([]string{a})
	wait()
	check("added during a scan", 2, 3)
	if err := set(a, b, " ", b+"/"); err != nil || len(l.Settings.Roots) != 2 {
		t.Error("the same folder twice, or an empty line: ", err, l.Settings.Roots)
	}
	check("two folders", 2, 3)

	for _, r := range [][]string{{a, b, top}, {top, a}} {
		if err := set(r...); err == nil {
			t.Errorf("accepted %q", r)
		}
	}
	yes := true
	if err := l.edit(request{ID: find(t, l, "Game One v1").ID, Hide: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := set(b); err != nil {
		t.Fatal(err)
	}
	check("a removed", 1, 1)
	if err := set(top); err != nil {
		t.Fatal(err)
	}
	check("the folder above both", 2, 3)
	if c := find(t, l, "Game One v1"); !c.Hidden || c.Root != top || c.Missing {
		t.Errorf("a game that came back: %+v", c)
	}
}

// An ignored folder leaves the shelves at once and is not read. What the user said about its games stays.
func TestIgnoredFolders(t *testing.T) {
	drive := t.TempDir()
	for _, p := range []string{"Game One v1", "Bits/Ant", "Bits/Bee", "Bits/Cow", "Wrapped/Inner"} {
		gameFiles(t, filepath.Join(drive, p), "x.exe", 1)
	}
	l := newLibrary(t, drive)
	shelf := l.Settings.Shelf
	gameFiles(t, filepath.Join(shelf, "On This PC"), "pc.exe", 1)
	set := func(ignore ...string) error {
		for i, p := range ignore {
			ignore[i] = filepath.Join(drive, p)
		}
		err := l.configure(&Settings{Roots: []string{drive}, Ignore: append(ignore, " "), Shelf: shelf})
		for busy := true; busy; time.Sleep(5 * time.Millisecond) {
			l.mu.Lock()
			busy = l.scan.Active
			l.mu.Unlock()
		}
		return err
	}
	check := func(when string, want ...string) {
		t.Helper()
		var got []string
		for _, g := range l.games() {
			got = append(got, g.Title)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	if err := set(); err != nil {
		t.Fatal(err)
	}
	check("all", "Ant", "Bee", "Cow", "Game One", "On This PC", "Wrapped")
	name := "My Bee"
	if err := l.edit(request{ID: find(t, l, "Bee").ID, Title: &name}); err != nil {
		t.Fatal(err)
	}

	l.Settings.Ignore = []string{filepath.Join(drive, "Bits")}
	check("before the next scan", "Game One", "On This PC", "Wrapped")
	if err := set("Bits", "Bits/Ant", "Wrapped/Inner"); err != nil || len(l.Settings.Ignore) != 2 {
		t.Error(err, l.Settings.Ignore)
	}
	check("ignored", "Game One", "On This PC")
	l.Settings.Ignore = append(l.Settings.Ignore, filepath.Join(shelf, "On This PC"))
	l.scanLocal()
	check("on this computer too", "Game One")
	for _, bad := range []string{"", ".."} {
		if set(bad) == nil {
			t.Errorf("ignores %q, which holds the library", bad)
		}
	}
	if l.configure(&Settings{Roots: []string{drive}, Ignore: []string{"Bits"}, Shelf: shelf}) == nil {
		t.Error("accepted half a path")
	}
	if err := set("Bits/Cow"); err != nil {
		t.Fatal(err)
	}
	check("back again", "Ant", "Game One", "My Bee", "On This PC", "Wrapped")

	if err := set(); err != nil {
		t.Fatal(err)
	}
	check("nothing ignored", "Ant", "Cow", "Game One", "My Bee", "On This PC", "Wrapped")
}
