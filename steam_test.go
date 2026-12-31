package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// The answers have the shape of the real store API.
func TestSteamLookup(t *testing.T) {
	var asked []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.String())
		switch {
		case r.URL.Path == "/api/storesearch/" && strings.HasPrefix(r.URL.Query().Get("term"), "Gardeners"):
			fmt.Fprint(w, `{"total":2,"items":[{"type":"app","name":"Gardener's Oath Soundtrack","id":1,"price":{"final":1}},{"type":"app","name":"Gardener's Oath® Mirage","id":7}]}`)
		case r.URL.Path == "/api/storesearch/":
			fmt.Fprint(w, `{"total":1,"items":[{"type":"app","name":"Something Else","id":2}]}`)
		case r.URL.Path == "/api/appdetails":
			fmt.Fprintf(w, `{"7":{"success":true,"data":{"short_description":"Hide &amp; seek","header_image":"http://%s/header.jpg","developers":["Studio"],"genres":[{"id":"1","description":"Action"}],"release_date":{"date":"Oct 5, 2023"}}}}`, r.Host)
		case r.URL.Path == "/header.jpg":
			w.Write([]byte("\xff\xd8\xff\xe0 picture"))
		default: // newer games have no picture at the usual address
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	defer func(a, b, c string) { steamAPI, steamImages, steamWeb = a, b, c }(steamAPI, steamImages, steamWeb)
	steamAPI, steamImages, steamWeb = s.URL, s.URL+"/img/", s.URL
	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := l.lookup("k", "Gardeners Oath Mirage")
	if err != nil || m.AppID != 7 || m.Name != "Gardener's Oath Mirage" || !m.Cover || m.About != "Hide & seek" || m.Year != "2023" || m.Studio != "Studio" || m.Genres != "Action" {
		t.Fatalf("%+v %v", m, err)
	}
	if b, _ := os.ReadFile(l.coverFile("k")); !strings.HasSuffix(string(b), "picture") {
		t.Error("no cover file")
	}
	if m, err := l.lookup("x", "Unknown Thing"); err != nil || m.AppID != 0 || m.Cover {
		t.Errorf("accepted a different game: %+v %v", m, err)
	}
	for _, u := range asked {
		if strings.Contains(u, "TAG") || strings.Contains(u, l.data) {
			t.Error("sent more than a title: ", u)
		}
	}
}

// How a folder title and a store title for the same game tend to differ.
func TestNearTitle(t *testing.T) {
	for _, c := range []struct {
		want, got string
		ok        bool
	}{
		{"101 Frogs Hidden in Rome", "Hidden Pets: 101 Frogs in Rome", true},
		{"2 Boats 2 Tiny Harbours", "2 Boats in 2 Tiny Harbours", true},
		{"40ZZ Copper Lamp", "40ZZ - Copper Lamp DLC", true},
		{"Lantern 64", "Lantern 64: Lights Never Fade", true},
		{"Tea Tower", "Tea Tower - Mountain Teahouse Tycoon", true},
		{"Nevada Moonlight Remake", "Nevada Moonlight® VR Remake", true},
		{"Quilt 50", "Quilt 50: The Anniversary Celebration", true},
		{"Lantern 64", "Lantern 64 - Supporter Edition Pack", false},
		{"Quilt 50", "Quilt 50: Original Game Soundtrack", false},
		{"Marble", "Marble: Book One", false},
		{"101 Frogs Hidden in Rome", "Hidden Pets: 101 Frogs in Oslo", false},
		{"2 Boats 2 Tiny Harbours", "Boats in Tiny Harbours", false},
	} {
		if nearTitle(c.want, c.got) != c.ok {
			t.Errorf("%s / %s: want %v", c.want, c.got, c.ok)
		}
	}
}

// The user can search, pick, confirm or rule out a match, and a rescan leaves that choice alone.
func TestSteamByHand(t *testing.T) {
	var terms []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		term := r.URL.Query().Get("term")
		switch {
		case r.URL.Path == "/api/storesearch/":
			terms = append(terms, term)
			if term == "Boat Menders" {
				fmt.Fprint(w, `{"items":[{"type":"sub","name":"Boat Menders Bundle","id":1},{"type":"app","name":"Boat Menders™","id":9,"tiny_image":"x.jpg"}]}`)
			} else if term == "Song of Sea Evermor" {
				fmt.Fprint(w, `{"items":[{"type":"app","name":"Song of Sea Evermör","id":5}]}`)
			} else {
				fmt.Fprint(w, `{"items":[]}`)
			}
		case r.URL.Path == "/api/appdetails" && r.URL.Query().Get("appids") == "9":
			fmt.Fprint(w, `{"9":{"success":true,"data":{"name":"Boat Menders™","capsule_image":"c.jpg"}}}`)
		case r.URL.Path == "/api/appdetails":
			fmt.Fprint(w, `{"5":{"success":false}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	defer func(a, b, c string) { steamAPI, steamImages, steamWeb = a, b, c }(steamAPI, steamImages, steamWeb)
	steamAPI, steamImages, steamWeb = s.URL, s.URL+"/img/", s.URL

	items, used, err := findSteam("Boat Menders - SuperHero")
	if err != nil || used != "Boat Menders" || len(items) != 1 || items[0].ID != 9 || items[0].Name != "Boat Menders" || terms[0] != "Boat Menders SuperHero" {
		t.Errorf("%+v %q %v, searched %q", items, used, err, terms)
	}
	if items, _, err = findSteam("https://store.steampowered.com/app/9/Boat_Menders/"); err != nil || len(items) != 1 || items[0].Name != "Boat Menders" || items[0].Image != "c.jpg" {
		t.Errorf("link: %+v %v", items, err)
	}
	if id, _, near, _ := matchSteam("Song of Sea Evermor"); id != 5 || near {
		t.Error("an accent in the Steam name hides the game")
	}

	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.Copies = map[string]*Copy{"a": {ID: "a", Title: "Boat Menders SuperHero"}, "b": {ID: "b", Title: "Boatmenders"}, "c": {ID: "c", Title: "Close"}}
	l.Meta = map[string]*Meta{"boatmenderssuperhero": {}, "close": {AppID: 7, Name: "Close: One", Near: true}}
	if err := l.match("a", "", 5, ""); err == nil {
		t.Error("linked to a game Steam does not show")
	}
	for _, id := range []string{"a", "b"} {
		if err := l.match(id, "", 9, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.edit(request{ID: "c", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	g := l.games()
	if len(g) != 2 || g[0].Title != "Boat Menders" || len(g[0].Copies) != 2 || !g[0].Meta.Chosen || g[1].Title != "Close: One" || g[1].Meta.Near {
		t.Errorf("after matching: %+v", g)
	}
	l.Settings.Steam = false // no lookup behind this test
	name := "My Own Name"
	if err := l.edit(request{ID: "c", Title: &name}); err != nil {
		t.Fatal(err)
	}
	if m := l.Meta["myownname"]; m == nil || m.AppID != 7 || l.games()[1].Title != name {
		t.Errorf("a new name lost the match: %+v", m)
	}
	if err := l.edit(request{ID: "a", Unmatch: true}); err != nil {
		t.Fatal(err)
	}
	if a, b := l.Meta["boatmenderssuperhero"], l.Meta["boatmenders"]; a.AppID != 0 || !a.Chosen || a.Cover || b.AppID != 9 {
		t.Errorf("only the wrong one loses its match: %+v %+v", a, b)
	}
	if g := l.games(); len(g) != 3 || g[1].Title != "Boat Menders SuperHero" || g[1].Copies[0].ID != "a" {
		t.Errorf("after undoing a match: %+v", g)
	}

	// Two folders spell one title differently. Only the full spelling finds it.
	steamPause, terms = 0, nil
	l.Settings.Steam = true
	l.Copies = map[string]*Copy{"c": l.Copies["c"], "d": {ID: "d", Title: "Song of Sea Evermor"}}
	for i := range 9 {
		l.Copies[fmt.Sprint(i)] = &Copy{ID: fmt.Sprint(i), Title: "Song of SeaEvermor"}
	}
	l.startCovers()
	for busy := true; busy; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		busy = l.covers.Active
		l.mu.Unlock()
	}
	if len(terms) != 1 || terms[0] != "Song of Sea Evermor" || l.Meta["songofseaevermor"].AppID != 5 {
		t.Errorf("searched for %q", terms)
	}

	// An older library: misses are tried again, choices are kept.
	l.Meta["miss"], l.Meta["refused"], l.Matching = &Meta{}, &Meta{}, 0
	if err := os.WriteFile(l.coverFile("refused"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	l.touch()
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	if l, err = openLibrary(l.data); err != nil {
		t.Fatal(err)
	}
	if l.Meta["miss"] != nil || l.Meta["refused"] == nil || l.Meta["boatmenders"] == nil || l.Meta["myownname"] == nil {
		t.Errorf("reopened: %v", l.Meta)
	}
}

// Newer games keep the portrait cover at an address that only the store knows. Libraries from before Attic knew that are repaired.
func TestPortraits(t *testing.T) {
	picture := func(w, h int) []byte {
		var b bytes.Buffer
		png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)))
		return b.Bytes()
	}
	asked, names, down := 0, 0, false
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/appdetails":
			id := r.URL.Query().Get("appids")
			fmt.Fprintf(w, `{"%s":{"success":true,"data":{"name":"Game %s","header_image":"http://%s/header.jpg","content_descriptors":{"ids":[1,%s,5]}}}}`, id, id, r.Host, map[string]string{"3": "2", "4": "4"}[id])
		case "/IStoreBrowseService/GetItems/v1/":
			asked++
			if down {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			if q := r.URL.Query().Get("input_json"); !strings.Contains(q, `"ids":[{"appid":`) || !strings.Contains(q, `"include_assets":true,"include_tag_count":20`) {
				t.Errorf("asked with %s", q)
			}
			fmt.Fprint(w, `{"response":{"store_items":[{"appid":3,"assets":{"asset_url_format":"steam/apps/3/${FILENAME}?t=1","library_capsule":"abc/library_600x900.jpg"},"tagids":[7,9,8],"content_descriptorids":[1,2,5]},{"appid":4,"content_descriptorids":[1,3,4,5],"assets":{"asset_url_format":"steam/apps/4/${FILENAME}?t=1","header":"abc/header.jpg"}}]}}`)
		case "/IStoreService/GetTagList/v1/":
			names++
			fmt.Fprint(w, `{"response":{"tags":[{"tagid":7,"name":"Horror"},{"tagid":8,"name":"Co-op"}]}}`)
		case "/img/steam/apps/3/abc/library_600x900.jpg":
			w.Write(picture(20, 30))
		case "/header.jpg":
			w.Write(picture(40, 20))
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	defer func(a, b, c string, d time.Duration) { steamAPI, steamImages, steamWeb, steamPause = a, b, c, d }(steamAPI, steamImages, steamWeb, steamPause)
	steamAPI, steamImages, steamWeb, steamPause = s.URL, s.URL+"/img/", s.URL, 0
	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for id, wide := range map[int]bool{3: false, 4: true} {
		if m, err := l.details(fmt.Sprint("k", id), id); err != nil || !m.Cover || m.Wide != wide || m.Adult != (id == 4) || fmt.Sprint(m.Tags) != map[int]string{3: "[Horror Co-op]", 4: "[]"}[id] {
			t.Errorf("game %d: %+v %v", id, m, err)
		}
	}
	down = true
	if m, err := l.details("k3", 3); err != nil || !m.Cover || !m.Wide {
		t.Errorf("without the address, the wide picture has to do: %+v %v", m, err)
	}
	down, asked = false, 0

	// k3 and k4 have the wide picture now. The library file is from before Wide existed.
	l.Meta = map[string]*Meta{"k3": {AppID: 3, Name: "Game 3", Cover: true}, "k4": {AppID: 4, Name: "Game 4", Cover: true}, "unknown": {}}
	l.Matching = 1
	l.touch()
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	if l, err = openLibrary(l.data); err != nil {
		t.Fatal(err)
	}
	if !l.Meta["k3"].Wide || !l.Meta["k4"].Wide || l.Meta["unknown"] == nil {
		t.Errorf("reopened: %+v", l.Meta)
	}
	l.startCovers()
	for busy := true; busy; time.Sleep(5 * time.Millisecond) {
		l.mu.Lock()
		busy = l.covers.Active
		l.mu.Unlock()
	}
	if l.Meta["k3"].Wide || !l.Meta["k4"].Wide || isWide(l.coverFile("k3")) || asked != 2 || l.Meta["k3"].Adult || !l.Meta["k4"].Adult || fmt.Sprint(l.Meta["k3"].Tags) != "[Horror Co-op]" || names != 2 {
		t.Errorf("after the repair: %+v %+v, asked %d times", l.Meta["k3"], l.Meta["k4"], asked)
	}
	l.Copies = map[string]*Copy{"a": {ID: "a", Title: "K3"}, "b": {ID: "b", Title: "K4"}}
	adult := func() string { g := l.games(); return fmt.Sprint(g[0].Adult, g[1].Adult) }
	if s := adult(); s != "false true" {
		t.Error("by Steam's label: ", s)
	}
	yes, no := true, false
	if err := errors.Join(l.edit(request{ID: "a", Adult: &yes}), l.edit(request{ID: "b", Adult: &no})); err != nil || adult() != "true false" {
		t.Error("the user's word: ", adult(), err)
	}
}

func TestLinks(t *testing.T) {
	defer func(f func(string) error) { openURL = f }(openURL)
	var opened []string
	openURL = func(u string) error { opened = append(opened, u); return nil }
	s := &server{addr: "attic"}
	for _, u := range []string{"https://store.steampowered.com/app/2062430", "https://store.steampowered.com/search/?term=a%20b", "https://www.gog.com/en/game/x", "https://a-b.itch.io/x", "https://itch.io/search?q=x", "https://store.epicgames.com/en-US/p/x", // these only
		"https://gog.com.evil.example/x", "https://evilitch.io/x", "https://store.epicgames.com.evil.example/p/x", "http://a.itch.io/x",
		"http://store.steampowered.com/app/1", "https://store.steampowered.com.evil.example/", "https://x@evil.example/store.steampowered.com", `C:\Windows\System32\calc.exe`, "file:///C:/x.exe", "steam://run/1", ""} {
		b, _ := json.Marshal(map[string]string{"url": u})
		r := httptest.NewRequest("POST", "http://attic/api/link", bytes.NewReader(b))
		r.Header.Set("X-Attic", "1")
		s.routes().ServeHTTP(httptest.NewRecorder(), r)
	}
	if fmt.Sprint(opened) != "[https://store.steampowered.com/app/2062430 https://store.steampowered.com/search/?term=a%20b https://www.gog.com/en/game/x https://a-b.itch.io/x https://itch.io/search?q=x https://store.epicgames.com/en-US/p/x]" {
		t.Errorf("opened %q", opened)
	}
}
