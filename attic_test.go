package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skip(name + " is not installed")
	}
	c := exec.Command(name, args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// hashTree covers names, contents and times, so any write to the tree changes it.
func hashTree(t *testing.T, dir string) string {
	h := sha256.New()
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		i, err := os.Stat(p) // not d.Info: on Windows a folder's time can lag behind there
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(h, p, i.Size(), i.ModTime().UnixNano(), i.Mode())
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			h.Write(b)
		}
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil))
}

func newLibrary(t *testing.T, root string) *Library {
	t.Helper()
	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.Settings = Settings{Roots: []string{root}, Shelf: filepath.Join(t.TempDir(), "shelf")}
	go l.worker()
	scanNow(l)
	return l
}

func scanNow(l *Library) {
	l.scan.Active = true
	l.runScan(l.Settings.Roots)
}

func find(t *testing.T, l *Library, folder string) *Copy {
	t.Helper()
	for _, c := range l.Copies {
		if filepath.Base(c.Path) == folder {
			return c
		}
	}
	t.Fatalf("%s was not found", folder)
	return nil
}

func do(t *testing.T, l *Library, kind, id string) error {
	t.Helper()
	l.mu.Lock()
	err := l.enqueue(kind, id, false)
	l.mu.Unlock()
	if err != nil {
		return err
	}
	for range 3000 {
		time.Sleep(10 * time.Millisecond)
		l.mu.Lock()
		var j *Job
		for _, x := range l.jobs {
			if x.Copy == id {
				j = x
			}
		}
		if j == nil {
			l.mu.Unlock()
			return nil
		}
		if j.State == "failed" {
			err := fmt.Errorf("%s", j.Error)
			l.mu.Unlock()
			return err
		}
		l.mu.Unlock()
	}
	t.Fatal("job never ended")
	return nil
}

// The whole promise: every format goes out and back, saves survive, and the library is never touched.
func TestRoundTrip(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	big := make([]byte, 6<<20)
	rand.New(rand.NewSource(1)).Read(big)
	copy(big[3<<20:], bytes.Repeat([]byte("level data "), 100000)) // long runs exercise deflate64
	copy(big[5<<20:], big[4<<20:5<<20-50000])
	write(t, src+"/Game/Game.exe", append([]byte("MZ"), big[:2<<20]...))
	write(t, src+"/Game/Game_Data/level0", big)
	write(t, src+"/Game/UnityCrashHandler64.exe", []byte("MZcrash"))
	write(t, src+"/Game/save/slot1.sav", []byte("new game"))
	write(t, src+"/Game/empty.txt", nil)

	mk := func(folder string) string {
		d := filepath.Join(root, folder)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	run(t, src, "7z", "a", mk("Zip.Game.v1.0")+"/a.zip", "Game")
	run(t, src, "7z", "a", "-mm=Deflate64", mk("deflate64_game_1.1")+"/a.zip", "Game")
	run(t, src, "7z", "a", "-mm=LZMA", mk("Lzma Zip Game")+"/a.zip", "Game")
	run(t, src, "7z", "a", mk("Seven.Game-TAG1X")+"/a.7z", "Game")
	run(t, src, "7z", "a", "-v2m", mk("Seven Split Game")+"/a.7z", "Game")
	run(t, mk("Tar.Game.Windows"), "tar", "czf", "a.tar.gz", "-C", src, "Game") // tar takes C:\ for another computer
	run(t, src, "cp", "-r", "Game", mk("Folder.Game.v2"))
	made := 7
	if _, err := exec.LookPath("rar"); err == nil {
		run(t, src, "rar", "a", "-v2m", mk("Rar.Split.Game")+"/a.rar", "Game")
		run(t, src, "rar", "a", "-s", "-v2m", "-vn", mk("Old.Rar.Game")+"/a.rar", "Game")
		made = 9
	}
	before := hashTree(t, root)

	l := newLibrary(t, root)
	if len(l.Copies) != made {
		t.Fatalf("found %d releases", len(l.Copies))
	}
	for id, c := range l.Copies {
		name := filepath.Base(c.Path)
		if c.Problem != "" || c.Kind != "portable" || !strings.HasSuffix(c.Targets[0].Path, "Game.exe") || strings.Join(c.Platform, ",") != "windows" {
			t.Errorf("%s: %s %v %v %q", name, c.Kind, c.Platform, c.Targets, c.Problem)
			continue
		}
		if err := do(t, l, "unpack", id); err != nil {
			t.Errorf("%s: unpack: %v", name, err)
			continue
		}
		dir := l.Copies[id].Dir
		game := filepath.Join(dir, filepath.Dir(filepath.FromSlash(c.Targets[0].Path)))
		if b, _ := os.ReadFile(game + "/Game_Data/level0"); !bytes.Equal(b, big) {
			t.Errorf("%s: unpacked data differs", name)
		}
		if ch, err := l.changes(*l.Copies[id]); err != nil || len(ch) != 0 {
			t.Errorf("%s: untouched game reports %v %v", name, ch, err)
		}
		// Same size and same time as the original: only the content gives this save away.
		st, _ := os.Stat(game + "/save/slot1.sav")
		write(t, game+"/save/slot1.sav", []byte("level 99"))
		os.Chtimes(game+"/save/slot1.sav", st.ModTime(), st.ModTime())
		write(t, game+"/mods/hat.pak", []byte("a hat"))
		if err := do(t, l, "pack", id); err != nil {
			t.Errorf("%s: pack: %v", name, err)
			continue
		}
		if exists(dir) || l.Copies[id].Dir != "" {
			t.Errorf("%s: still on disk", name)
		}
		for range 2 { // the second round proves that kept files are kept again
			if err := do(t, l, "unpack", id); err != nil {
				t.Fatalf("%s: unpack again: %v", name, err)
			}
			a, _ := os.ReadFile(game + "/save/slot1.sav")
			b, _ := os.ReadFile(game + "/mods/hat.pak")
			if string(a) != "level 99" || string(b) != "a hat" {
				t.Errorf("%s: saves lost: %q %q", name, a, b)
			}
			if err := do(t, l, "pack", id); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if err := do(t, l, "check", id); err != nil {
			t.Errorf("%s: check: %v", name, err)
		}
	}
	if hashTree(t, root) != before {
		t.Error("the library folder was changed")
	}
}

func TestPackRefusesWithoutOriginal(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	write(t, src+"/Game.exe", []byte("MZ"))
	run(t, src, "7z", "a", root+"/My Game/a.zip", "Game.exe")
	l := newLibrary(t, root)
	c := find(t, l, "My Game")
	if err := do(t, l, "unpack", c.ID); err != nil {
		t.Fatal(err)
	}
	os.Rename(root, root+"-offline")
	defer os.RemoveAll(root + "-offline")
	if err := do(t, l, "pack", c.ID); err == nil || !exists(l.Copies[c.ID].Dir) {
		t.Fatal("removed a game whose original can't be read: ", err)
	}
	scanNow(l)
	if l.Copies[c.ID] == nil || l.online[root] {
		t.Fatal("an offline drive must not empty the library")
	}
	os.Rename(root+"-offline", root)
	os.Rename(root+"/My Game", root+"/Game.v2.Renamed")
	l.Copies[c.ID].Played = 60
	scanNow(l)
	if m := l.Copies[c.ID]; m == nil || m.Played != 60 || m.Missing || filepath.Base(m.Path) != "Game.v2.Renamed" {
		t.Fatalf("a renamed release lost its history: %+v", m)
	}
}

func TestBadArchives(t *testing.T) {
	src, root := t.TempDir(), t.TempDir()
	junk := make([]byte, 5<<20)
	rand.New(rand.NewSource(2)).Read(junk)
	write(t, src+"/Game.exe", junk)

	run(t, src, "7z", "a", "-v2m", root+"/Missing/a.7z", "Game.exe")
	os.Remove(root + "/Missing/a.7z.002")
	run(t, src, "7z", "a", "-pSecret", "-mhe=on", root+"/Locked/a.7z", "Game.exe")
	run(t, src, "7z", "a", "-pSecret", root+"/Locked Zip/a.zip", "Game.exe")
	run(t, src, "7z", "a", "-mx0", root+"/Rotten/a.7z", "Game.exe")
	b, _ := os.ReadFile(root + "/Rotten/a.7z")
	b[1<<20] ^= 1
	write(t, root+"/Rotten/a.7z", b)
	write(t, root+"/Loading/data.bin.!qB", []byte("x"))
	os.MkdirAll(root+"/Empty", 0o755)

	var evil bytes.Buffer
	z := zip.NewWriter(&evil)
	w, _ := z.Create("../../escaped.exe")
	io.WriteString(w, "MZ")
	h := &zip.FileHeader{Name: "link"}
	h.SetMode(fs.ModeSymlink | 0o777)
	w, _ = z.CreateHeader(h)
	io.WriteString(w, "../../..")
	z.Close()
	write(t, root+"/Evil/a.zip", evil.Bytes())

	l := newLibrary(t, root)
	for folder, want := range map[string]string{"Missing": "part 2", "Locked": "password", "Locked Zip": "password", "Loading": "downloading", "Empty": "empty"} {
		if c := find(t, l, folder); !strings.Contains(c.Problem, want) {
			t.Errorf("%s: %q", folder, c.Problem)
		}
	}
	rot := find(t, l, "Rotten")
	if err := do(t, l, "check", rot.ID); err == nil || !strings.Contains(l.Copies[rot.ID].Problem, "checksum") {
		t.Errorf("damage was not noticed: %v", err)
	}
	if err := do(t, l, "unpack", rot.ID); err == nil || l.Copies[rot.ID].Dir != "" {
		t.Error("unpacked a damaged game")
	}
	if err := do(t, l, "unpack", find(t, l, "Evil").ID); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("link out of the game: %v", err)
	}
	if left, _ := os.ReadDir(l.Settings.Shelf); len(left) != 0 {
		t.Errorf("failed unpacks left %v", left)
	}
}

func TestDiscover(t *testing.T) {
	defer func(h string) { hostOS = h }(hostOS)
	hostOS = "linux" // the copy for this system comes first
	root := t.TempDir()
	mz := []byte("MZ")
	write(t, root+"/Some Game [Big Repack]/setup.exe", mz)
	write(t, root+"/Some Game [Big Repack]/data-01.bin", mz)
	write(t, root+"/celeste_1.4.0.0_(64bit)_(40561)/setup_celeste_1.4.0.0_(64bit)_(40561).exe", mz)
	write(t, root+"/Disc.Game-TAGGED/disc-game.iso", mz)
	write(t, root+"/Deep.Game.v3/Deep Game/bin/win64/deepgame.exe", mz)
	write(t, root+"/Deep.Game.v3/Deep Game/_CommonRedist/vcredist_x64.exe", mz)
	write(t, root+"/Deep.Game.v3/readme.txt", mz)
	write(t, root+"/a_native_game_80249/start.sh", mz)
	write(t, root+"/Mac.Game.macOS/Mac Game.app/Contents/MacOS/macgame", mz)
	write(t, root+"/Linux/Sorted.Game.v1.0/SortedGame.x86_64", mz)
	write(t, root+"/loose-game-windows.exe", mz)
	write(t, root+"/A.Short.Hike.v1.0.Windows/hike.exe", mz)
	write(t, root+"/A.Short.Hike.v1.1.Linux/hike.x86_64", mz)
	write(t, root+"/A.Short.Hike.Update.v1.2/hike.exe", mz)
	l := newLibrary(t, root)
	got := map[string]string{}
	for _, g := range l.games() {
		c := g.Copies[0]
		got[g.Title] = fmt.Sprint(len(g.Copies), c.Kind, c.Platform)
	}
	want := map[string]string{
		"Some Game": "1installer[windows]", "Celeste": "1installer[windows]", "Disc Game": "1disc[]", "Deep Game": "1portable[windows]",
		"A Native Game": "1portable[linux]", "Mac Game": "1portable[mac]", "Sorted Game": "1portable[linux]", "Loose Game": "1portable[windows]",
		"A Short Hike": "3portable[linux]",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %v", got)
	}
}

func TestPlanAndSettings(t *testing.T) {
	root := t.TempDir()
	l := newLibrary(t, root)
	now := time.Now().Unix()
	for i, id := range []string{"old", "older", "want", "playing"} {
		l.Copies[id] = &Copy{ID: id, Title: id, Unpacked: 4 << 30, Dir: "x", LastPlayed: now - int64(i*100)}
	}
	l.Copies["want"].Dir = ""
	l.running["playing"] = time.Now()
	l.Settings.LimitGB = 12
	free, _ := freeSpace(t.TempDir())
	if free < 6<<30 {
		t.Skip("needs 6 GB free")
	}
	if p := l.plan("want"); p.Short != 0 || len(p.Evict) != 1 || p.Evict[0].ID != "older" {
		t.Errorf("%+v", p)
	}
	if err := l.configure(&Settings{Roots: []string{root}, Shelf: root + "/unpacked"}); err == nil {
		t.Error("allowed unpacking into the library")
	}
}
