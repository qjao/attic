package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// An old Attic finds a new one, puts it in its own place and hands over to it. This runs the real programs.
func TestUpdate(t *testing.T) {
	dir := t.TempDir()
	var asset []byte
	damaged := true
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer good":
			http.NotFound(w, r)
		case r.URL.Path == "/releases/latest":
			sum := sha256.Sum256(asset)
			if damaged {
				sum[0]++
			}
			var all []string
			for _, n := range []string{"Attic.exe", "attic-linux", "Attic-mac.zip"} {
				all = append(all, fmt.Sprintf(`{"name":%q,"url":"%s/%s","digest":"sha256:%x"}`, n, s.URL, n, sum))
			}
			fmt.Fprintf(w, `{"tag_name":"v1.10","assets":[%s]}`, strings.Join(all, ","))
		default:
			w.Write(asset)
		}
	}))
	defer s.Close()

	build := func(version string) string {
		p := filepath.Join(dir, "built "+version)
		if out, err := exec.Command("go", "build", "-ldflags", "-X main.version="+version+" -X main.github="+s.URL, "-o", p, ".").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return p
	}
	exe := filepath.Join(dir, "My Attic.exe")
	if err := os.Rename(build("1.9"), exe); err != nil {
		t.Fatal(err)
	}
	fresh, err := os.ReadFile(build("1.10"))
	if err != nil {
		t.Fatal(err)
	}
	if asset = fresh; runtime.GOOS == "darwin" {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		f, _ := z.Create("Attic.app/Contents/MacOS/attic")
		f.Write(fresh)
		z.Close()
		asset = b.Bytes()
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	old := exec.Command(exe, "-quiet", "-port", addr[strings.LastIndex(addr, ":")+1:], "-data", filepath.Join(dir, "data"))
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	post := func(action, body string) string {
		q, _ := http.NewRequest("POST", "http://"+addr+"/api/"+action, strings.NewReader(body))
		q.Header.Set("X-Attic", "1")
		r, err := http.DefaultClient.Do(q)
		if err != nil {
			return err.Error()
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}
	defer post("quit", "{}")
	var state struct {
		Version string
		Update  Update
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 150 {
			state.Version, state.Update = "", Update{}
			if r, err := http.Get("http://" + addr + "/api/state"); err == nil {
				json.NewDecoder(r.Body).Decode(&state)
				r.Body.Close()
			}
			if ok() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("%s: still %+v", what, state)
	}

	wait("no key", func() bool { return state.Version == "1.9" && state.Update.Locked && state.Update.Newer == "" })
	if out := post("key", `{"Store":"github","Key":"bad"}`); !strings.Contains(out, "does not show") {
		t.Error("a bad key: ", out)
	}
	if out := post("key", `{"Store":"github","Key":" good\n"}`); !strings.Contains(out, "true") {
		t.Error("a good key: ", out)
	}
	wait("a newer version", func() bool { return state.Update.Newer == "1.10" && !state.Update.Locked })

	if out := post("update", "{}"); !strings.Contains(out, "damaged") {
		t.Error("a damaged download: ", out)
	}
	wait("after a failure", func() bool { return state.Version == "1.9" && !state.Update.Busy })

	damaged = false
	if out := post("update", "{}"); !strings.Contains(out, "true") {
		t.Fatal(out)
	}
	wait("the new one", func() bool { return state.Version == "1.10" && state.Update.Newer == "" })
	if err := old.Wait(); err != nil {
		t.Error("the old one did not end well: ", err)
	}
	if b, _ := os.ReadFile(exe); !bytes.Equal(b, fresh) {
		t.Error("the program is not the new one")
	}
	wait("leftovers", func() bool { return !exists(exe+".old") && !exists(exe+".new") })
	post("quit", "{}")
	wait("the end", func() bool { return state.Version == "" })
	time.Sleep(200 * time.Millisecond) // Windows frees the program file a moment later
}
