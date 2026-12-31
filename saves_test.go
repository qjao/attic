package main

import (
	"archive/zip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/unicode"
)

const testList = `---
"Moss \"Rally\"":
  files:
    "<home>/AppData/LocalLow/Hedge Row/Moss Rally/Steam/<storeUserId>":
      tags:
        - save
      when:
        - os: windows
          store: steam
    "<home>/AppData/LocalLow/Hedge Row/Moss Rally/prefs.json":
      tags:
        - config
  steam:
    id: 11
Fern Hollow:
  files:
    "<winDocuments>/Fern/*.sav":
      tags:
        - save
    "<winDocuments>":
      tags:
        - save
    "<base>/********":
      tags:
        - save
    "<base>/Saves":
      tags:
        - save
        - config
  id:
    steamExtra:
      - 13
  steam:
    id: 12
Lantern Works:
  files:
    "<home>/.config/unity3d/Two Wicks/Lantern Works/<storeUserId>/profile.bin":
      tags:
        - save
      when:
        - os: linux
  registry:
    HKEY_CURRENT_USER/Software/Two Wicks/Lantern Works:
      tags:
        - save
    HKEY_LOCAL_MACHINE/Software/Two Wicks:
      tags:
        - save
Not In The Library:
  steam:
    id: 99
`

func TestSaves(t *testing.T) {
	defer func(h, u string, d func() []userDir) { hostOS, savesList, userDirs = h, u, d }(hostOS, savesList, userDirs)
	hostOS = "windows"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, testList) }))
	defer s.Close()
	savesList = s.URL
	home, pc := t.TempDir(), t.TempDir()
	low, docs := home+"/AppData/LocalLow", home+"/Documents"
	userDirs = func() []userDir {
		return []userDir{{"<winLocalAppDataLow>", "AppData LocalLow", low}, {"<winDocuments>", "Documents", docs}, {"<winLocalAppData>", "AppData Local", home + "/AppData/Local"}, {"<home>", "Home", home}}
	}
	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.Settings = Settings{Shelf: pc, Backups: filepath.Join(t.TempDir(), "Backups")}
	for i, title := range []string{"Moss Rally", "Fern Hollow", "Lantern Works", "Tin Orchard", "Quiet Pier", "Only Settings"} {
		gameFiles(t, pc+"/"+title, "game.exe", i)
	}
	l.Meta["mossrally"] = &Meta{AppID: 11, Name: "Moss Rally"}
	l.Meta["fernhollow"] = &Meta{AppID: 13, Name: "Fern Hollow"}
	l.scanLocal()

	moss := low + "/Hedge Row/Moss Rally"
	write(t, moss+"/GoG/world1.dat", []byte("first world")) // another store, without an account
	write(t, moss+"/Player.log", []byte("noise"))
	write(t, moss+"/prefs.json", []byte("{}"))
	write(t, docs+"/Fern/a.sav", []byte("a"))
	write(t, docs+"/Fern/notes.txt", []byte("mine"))
	write(t, docs+"/letter.txt", []byte("private"))
	write(t, pc+"/Fern Hollow/Saves/b.dat", []byte("b"))
	write(t, low+"/Two Wicks/Lantern Works/765/profile.bin", []byte("p")) // listed for Linux only
	write(t, low+"/Rust/Tin Orchard/save_1.json", []byte("t"))            // not listed at all
	write(t, low+"/Rust/Tin Orchard/Unity/x/Analytics/save.json", []byte("noise"))
	write(t, low+"/Rust/Only Settings/settings.json", []byte("{}"))
	write(t, low+"/Rust/Only Settings/Player-prev.log", []byte("noise"))

	l.findSaves()
	look := func(title string) (id, got string) {
		g := game(t, l, title)
		id = g.Copies[0].ID
		x, err := l.savesOf(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range x["places"].([]SavePlace) {
			rel := strings.NewReplacer(filepath.ToSlash(low), "low", filepath.ToSlash(docs), "docs", filepath.ToSlash(pc), "pc").Replace(filepath.ToSlash(p.Dir))
			got += fmt.Sprint(rel, " ", p.Count, "; ")
		}
		n := 0
		if g.Saves != nil {
			n = g.Saves.Count
		}
		return id, got + fmt.Sprint(n)
	}
	for title, want := range map[string]string{
		"Moss Rally":    "low/Hedge Row/Moss Rally/GoG 1; 1",
		"Fern Hollow":   "docs/Fern 1; pc/Fern Hollow/Saves 1; 2",
		"Lantern Works": "low/Two Wicks/Lantern Works/765 1; 1",
		"Tin Orchard":   "low/Rust/Tin Orchard 1; 1",
		"Only Settings": "0",
		"Quiet Pier":    "0",
	} {
		if _, got := look(title); got != want {
			t.Errorf("%s: %s, want %s", title, got, want)
		}
	}

	// A backup, then more play, then back again.
	id, _ := look("Moss Rally")
	made := func(want string) {
		t.Helper()
		r, err := l.backUp([]string{id})
		if got := fmt.Sprint(r["made"], r["same"], r["failed"], err); got != want {
			t.Errorf("backup: %s, want %s", got, want)
		}
	}
	old := time.Unix(1700000000, 0)
	os.Chtimes(moss+"/GoG/world1.dat", old, old)
	made("1 0 [] <nil>")
	made("0 1 [] <nil>")
	x, _ := l.savesOf(id)
	first := x["backups"].([]Backup)[0].Name
	write(t, moss+"/GoG/world1.dat", []byte("first world, later"))
	write(t, moss+"/GoG/world2.dat", []byte("second world"))
	if err := l.putBack(id, first); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(moss + "/GoG/world1.dat")
	if b, _ := os.ReadFile(moss + "/GoG/world1.dat"); string(b) != "first world" || !st.ModTime().Equal(old) || exists(moss+"/GoG/world2.dat") || !exists(moss+"/Player.log") {
		t.Errorf("put back: %q %v", b, st.ModTime())
	}
	x, _ = l.savesOf(id)
	kept := x["backups"].([]Backup)
	if len(kept) != 2 {
		t.Fatalf("the saves from before were not kept: %+v", kept)
	}
	if err := l.putBack(id, kept[0].Name); err != nil || !exists(moss+"/GoG/world2.dat") {
		t.Errorf("undoing it: %v", err)
	}

	// Backups stay with a game that gets another title.
	name := "Moss Rally Deluxe"
	if err := l.edit(request{ID: id, Title: &name}); err != nil {
		t.Fatal(err)
	}
	if x, _ := l.savesOf(id); len(x["backups"].([]Backup)) != 3 {
		t.Errorf("renamed: %+v", x)
	}

	// Nothing leaves the folders of a game, whatever a zip says.
	bad := filepath.Join(l.Settings.Backups, "Moss Rally", "2030-01-01 00.00.00.zip")
	for _, entry := range []string{"AppData LocalLow/../../evil.txt", "Elsewhere/evil.txt", "Registry/HKEY_CURRENT_USER/Software/Other.reg"} {
		f, _ := os.Create(bad)
		z := zip.NewWriter(f)
		w, _ := z.Create(entry)
		w.Write([]byte("x"))
		z.Close()
		f.Close()
		if err := l.putBack(id, filepath.Base(bad)); err == nil {
			t.Errorf("%s was accepted", entry)
		}
	}
	os.Remove(bad)
	if err := l.putBack(id, "../x.zip"); err == nil {
		t.Error("a path is not a backup")
	}

	// A folder picked by hand.
	pier, _ := look("Quiet Pier")
	write(t, home+"/Odd Place/data", []byte("q"))
	if err := l.pickSaves(pier, home); err == nil {
		t.Error("the whole home folder was accepted")
	}
	if err := l.pickSaves(pier, home+"/Odd Place"); err != nil {
		t.Fatal(err)
	}
	l.scanLocal()
	l.findSaves()
	if _, got := look("Quiet Pier"); !strings.HasSuffix(got, "Odd Place 1; 1") {
		t.Errorf("picked: %s", got)
	}
}

func TestOnlyKeys(t *testing.T) {
	known := []string{`HKEY_CURRENT_USER\Software\Two Wicks\Lantern Works`}
	for text, ok := range map[string]bool{
		"Windows Registry Editor Version 5.00\r\n\r\n[HKEY_CURRENT_USER\\SOFTWARE\\Two Wicks\\Lantern Works]\r\n\"a\"=\"1\"\r\n\r\n[HKEY_CURRENT_USER\\SOFTWARE\\Two Wicks\\Lantern Works\\Sub]\r\n": true,
		"[HKEY_CURRENT_USER\\Software\\Two Wicks\\Lantern Works 2]\r\n": false,
		"[HKEY_CURRENT_USER\\Software\\Microsoft\\Windows]\r\n":         false,
		" [-HKEY_CURRENT_USER\\Software\\Two Wicks\\Lantern Works]\r\n": false,
	} {
		b, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		if err := onlyKeys(b, known); (err == nil) != ok {
			t.Errorf("%q: %v", text, err)
		}
	}
}
