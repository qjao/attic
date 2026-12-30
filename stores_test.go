package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func picture(w, h int) []byte {
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil)
	return b.Bytes()
}

func TestOtherStores(t *testing.T) {
	var asked []string
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/profile" || strings.HasPrefix(r.URL.Path, "/search") || strings.HasPrefix(r.URL.Path, "/games/") {
			if r.Header.Get("Authorization") != "Bearer good" {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"errors":["invalid key"]}`)
				return
			}
		}
		switch r.URL.Path {
		case "/v1/catalog":
			q := r.URL.Query().Get("query")
			if asked = append(asked, q); strings.HasPrefix(q, "like:Small Boat Extra") {
				fmt.Fprint(w, `{"products":[{"id":"3","title":"Unrelated"}]}`)
				return
			}
			fmt.Fprintf(w, `{"products":[{"id":"7","title":"Small Boat™","storeLink":"https://www.gog.com/en/game/small_boat","coverHorizontal":"h.png","releaseDate":"2021.02.03","developers":["Ann","Bob"]},
				{"id":"8","title":"Small Boats 2","storeLink":"https://www.gog.com/en/game/small_boats_2"}]}`)
		case "/v2/games/7":
			fmt.Fprintf(w, `{"description":"<b>Hi</b><br>Sail a <i>very</i> small boat &amp; find the seven islands that nobody has put on any map for a hundred years.<br>More","_links":{"store":{"href":"https://www.gog.com/en/game/small_boat"},"boxArtImage":{"href":"%s/tall"}},
				"_embedded":{"product":{"title":"Small Boat™","globalReleaseDate":"2021-02-03T00:00:00+02:00"},"developers":[{"name":"Ann"}],"tags":[{"name":"Adventure"},{"name":"Indie"}]}}`, s.URL)
		case "/profile":
			fmt.Fprint(w, `{"user":{}}`)
		case "/search/games":
			fmt.Fprint(w, `{"games":[{"id":7,"title":"Small Boat","url":"https://ann.itch.io/small-boat","classification":"game","cover_url":"a.gif","still_cover_url":"a.png","published_at":"2020-01-02T03:04:05Z"},{"id":9,"title":"Boat music","classification":"soundtrack"}]}`)
		case "/games/7":
			fmt.Fprintf(w, `{"game":{"id":7,"title":"Small Boat","url":"https://ann.itch.io/small-boat","short_text":"A boat.","cover_url":"%s/broad","user":{"username":"ann","display_name":"Ann B"}}}`, s.URL)
		case "/ann/hidden-boat/data.json":
			fmt.Fprint(w, `{"id":7,"title":"Hidden Boat","cover_image":"c.png","authors":[{"name":"Ann B","url":"https://ann.itch.io"}]}`)
		case "/ann/robot-check/data.json":
			fmt.Fprint(w, `<!DOCTYPE html><title>Just a moment...</title>`)
		case "/tall":
			w.Write(picture(60, 90))
		case "/broad":
			w.Write(picture(90, 60))
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	defer func(a, b, c string) { gogCatalog, gogAPI, itchAPI = a, b, c }(gogCatalog, gogAPI, itchAPI)
	defer func(p string) { itchPage = p }(itchPage)
	gogCatalog, gogAPI, itchAPI, itchPage = s.URL, s.URL, s.URL, s.URL+"/%s/%s/data.json"

	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.Copies["a"] = &Copy{ID: "a", Title: "Small Boat"}
	l.Copies["b"] = &Copy{ID: "b", Title: "Boat, small"}
	l.Copies["c"] = &Copy{ID: "c", Title: "Third"}
	l.Meta["third"] = &Meta{AppID: 7, Name: "Seven on Steam"}

	items, used, err := l.find("gog", "Small Boat Extra - Words")
	if err != nil || used != "Small Boat" || len(items) != 2 || items[0] != (hit{ID: 7, Name: "Small Boat", Image: "h_product_tile_256.jpg", Page: "https://www.gog.com/en/game/small_boat", Note: "2021, Ann, Bob"}) {
		t.Errorf("GOG search: %+v %q %v, asked %q", items, used, err, asked)
	}
	if items, _, err = l.find("gog", "https://www.gog.com/de/game/small_boats_2?x=1"); err != nil || len(items) != 1 || items[0].ID != 8 {
		t.Errorf("GOG address: %+v %v", items, err)
	}
	if err := l.match("a", "gog", 7, ""); err != nil {
		t.Fatal(err)
	}
	m := l.Meta["smallboat"]
	if m.Store != "gog" || !m.Cover || m.Wide || !m.Chosen || m.Year != "2021" || m.Genres != "Adventure, Indie" || m.About != "Sail a very small boat & find the seven islands that nobody has put on any map for a hundred years." {
		t.Errorf("GOG game: %+v", m)
	}

	if _, _, err := l.find("itch", "Small Boat"); err == nil {
		t.Error("itch.io was searched without a key")
	}
	if err := l.setKey("itch", "bad"); err != errItchKey || l.key("itch") != "" {
		t.Errorf("a refused key: %v, kept %q", err, l.key("itch"))
	}
	if err := l.setKey("itch", " good\n"); err != nil || l.key("itch") != "good" {
		t.Errorf("a good key: %v, kept %q", err, l.key("itch"))
	}
	if items, _, err = l.find("itch", "https://ann.itch.io/small-boat"); err != nil || len(items) != 1 || items[0] != (hit{ID: 7, Name: "Small Boat", Image: "a.png", Page: "https://ann.itch.io/small-boat", Note: "2020, ann"}) {
		t.Errorf("itch.io search: %+v %v", items, err)
	}
	if items, _, err = l.find("itch", "https://ann.itch.io/hidden-boat?x"); err != nil || len(items) != 1 || items[0] != (hit{ID: 7, Name: "Hidden Boat", Image: "c.png", Page: "https://ann.itch.io/hidden-boat", Note: "Ann B"}) {
		t.Errorf("a page that the search leaves out: %+v %v", items, err)
	}
	if _, _, err = l.find("itch", "https://ann.itch.io/robot-check"); err != errItchPage {
		t.Errorf("a page that programs can't read: %v", err)
	}
	if err := l.match("b", "itch", 7, ""); err != nil {
		t.Fatal(err)
	}
	if m := l.Meta["boatsmall"]; m.Store != "itch" || !m.Wide || m.Studio != "Ann B" || m.About != "A boat." {
		t.Errorf("itch.io game: %+v", m)
	}
	if n := len(l.games()); n != 3 {
		t.Errorf("number 7 in three stores became %d games", n)
	}
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(l.file()); bytes.Contains(b, []byte("good")) {
		t.Error("the key is in library.json")
	}
	if err := l.setKey("itch", ""); err != nil || exists(l.keyFile("itch")) {
		t.Errorf("the key was not forgotten: %v", err)
	}
}

func TestEpic(t *testing.T) {
	var asked []string
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write(picture(60, 80))
			return
		}
		var q struct{ Variables map[string]string }
		json.NewDecoder(r.Body).Decode(&q)
		one := fmt.Sprintf(`{"id":"i1","namespace":"n1","title":"A Small Boat®","description":"Sail.","releaseDate":"2099-01-01T00:00:00.000Z","offerType":"BASE_GAME","productSlug":"old/home","publisherDisplayName":"Ann",
			"keyImages":[{"type":"heroCarouselVideo","url":"com.epicgames.video://x"},{"type":"OfferImageWide","url":"https://cdn/w"},{"type":"OfferImageTall","url":"%s/tall"}],
			"offerMappings":null,"catalogNs":{"mappings":[{"pageSlug":"a-small-boat-4a7b2c"}]},"tags":[{"name":"Puzzle","groupName":"genre"},{"name":"Windows","groupName":"platform"},null]}`, strings.Replace(s.URL, "http://", "https://", 1))
		switch term := q.Variables["term"]; {
		case q.Variables["id"] == "i1" && q.Variables["namespace"] == "n1":
			fmt.Fprintf(w, `{"data":{"Catalog":{"catalogOffer":%s}}}`, one)
		case q.Variables["id"] != "":
			fmt.Fprint(w, `{"errors":[{"message":"not found"}],"data":{"Catalog":{"catalogOffer":null}}}`)
		default:
			if asked = append(asked, term); term == "A small boat" {
				fmt.Fprintf(w, `{"data":{"Catalog":{"searchStore":{"elements":[%s]}}}}`, one)
			} else {
				fmt.Fprint(w, `{"data":{"Catalog":{"searchStore":{"elements":[]}}}}`)
			}
		}
	}))
	defer s.Close()
	defer func(e string) { epicStore = e }(epicStore)
	epicStore = s.URL
	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.Copies["a"] = &Copy{ID: "a", Title: "Small Boat"}
	items, used, err := l.find("epic", "A small boat 4a7b2c")
	if err != nil || used != "A small boat" || len(items) != 1 {
		t.Fatalf("search: %+v %q %v, asked %q", items, used, err, asked)
	}
	if x := items[0]; x.Name != "A Small Boat" || x.Ref != "n1/i1" || x.Page != "https://store.epicgames.com/en-US/p/a-small-boat-4a7b2c" || x.Note != "Ann" || x.Image != "https://cdn/w?resize=1&quality=medium&w=240&h=135" || x.ID <= 0 || x.ID >= 1<<53 {
		t.Errorf("result: %+v", x)
	}
	asked = nil
	if items, _, err = l.find("epic", "a nice of the"); err != nil || len(items) != 0 || fmt.Sprint(asked) != "[a nice of the a nice of a nice]" {
		t.Errorf("small words alone were searched for: %q %v", asked, err)
	}
	if err := l.match("a", "epic", 1, "n1/other"); err == nil {
		t.Error("a game that is not there was matched")
	}
	client.Transport = plain{}
	defer func() { client.Transport = nil }()
	if err := l.match("a", "epic", 1, "n1/i1"); err != nil {
		t.Fatal(err)
	}
	if m := l.Meta["smallboat"]; m.Store != "epic" || m.AppID != epicNumber("n1/i1") || !m.Cover || m.Wide || m.Year != "" || m.Genres != "Puzzle" || m.About != "Sail." || m.Studio != "Ann" {
		t.Errorf("game: %+v", m)
	}
}

// plain lets a test server without a certificate stand in for an https address.
type plain struct{}

func (plain) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme = "http"
	return http.DefaultTransport.RoundTrip(r)
}

func TestOwnDetails(t *testing.T) {
	l, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l.Copies["a"] = &Copy{ID: "a", Title: "Boat"}
	l.Copies["b"] = &Copy{ID: "b", Title: "Boat"}
	yes, title := true, "Big Boat"
	jpg := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(picture(60, 90))
	if err := l.edit(request{ID: "a", Adult: &yes, Title: &title, Picture: jpg, Own: &Own{About: " Mine ", Year: "1999", Tags: []string{" co-op ", "Co-Op", "", "done"}, Cover: "../x"}}); err != nil {
		t.Fatal(err)
	}
	g := l.games()
	if len(g) != 1 || !g[0].Adult || g[0].Title != "Big Boat" || g[0].Own == nil || g[0].Own.About != "Mine" || fmt.Sprint(g[0].Own.Tags) != "[co-op done]" || !exists(l.coverFile(g[0].Own.Cover)) {
		t.Fatalf("after the edit: %+v %+v", g[0], g[0].Own)
	}
	cover := g[0].Own.Cover
	if err := l.edit(request{ID: "a", Unmatch: true}); err != nil || l.games()[0].Own == nil {
		t.Errorf("the details went away with the store match: %v", err)
	}
	if err := l.edit(request{ID: "b", Own: &Own{Year: "2000", Cover: cover}}); err != nil || l.Copies["a"].Own.Cover != cover || l.Copies["a"].Own.Year != "2000" {
		t.Errorf("keeping the cover: %v %+v", err, l.Copies["a"].Own)
	}
	if err := l.edit(request{ID: "b", Own: &Own{Cover: "../library"}}); err != nil || l.Copies["a"].Own != nil {
		t.Errorf("empty details: %v %+v", err, l.Copies["a"].Own)
	}
	if err := l.edit(request{ID: "b", Own: &Own{}, Picture: "data:text/html;base64,PGI+"}); err == nil {
		t.Error("something else than a picture was accepted")
	}
}
