package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Attic matches games by itself on Steam only. In the other stores the user searches and picks.
var (
	gogCatalog = "https://catalog.gog.com"
	gogAPI     = "https://api.gog.com"
	itchAPI    = "https://api.itch.io"
	epicStore  = "https://store.epicgames.com/graphql"                                                 // what their own store page asks; it needs no key
	itchPage   = "https://%s.itch.io/%s/data.json"                                                     // what the site tells other pages about one game
	storeNames = map[string]string{"": "Steam", "gog": "GOG", "itch": "itch.io", "epic": "Epic Games"} // by Meta.Store

	reGogLink  = regexp.MustCompile(`gog\.com/(?:[A-Za-z-]+/)?game/(\w+)`)
	reItchLink = regexp.MustCompile(`([\w-]+)\.itch\.io/([\w-]+)`)
	reImage    = regexp.MustCompile(`\.(png|jpg|webp)$`) // the full picture is 100 times the size of the one for lists
	reEpicLink = regexp.MustCompile(`epicgames\.com/(?:[A-Za-z-]+/)?(?:p|product|bundles)/([\w-]+)`)
	reLines    = regexp.MustCompile(`(?i)<(br|hr|/p|/h\d|/li|/div)\b[^>]*>`)
	reTags     = regexp.MustCompile(`<[^>]*>`)

	errItchKey  = errors.New("the key was not accepted by itch.io")
	errItchPage = errors.New("itch.io did not show this page to Attic. You can fill in the game yourself with “Edit details”")
)

// hit is one search result in a store.
type hit struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Image string `json:"image"`
	Page  string `json:"page,omitempty"` // Steam's follows from the id
	Note  string `json:"note,omitempty"` // tells games with the same name apart
	Ref   string `json:"ref,omitempty"`  // for a store whose entries have no number: what to ask it for
}

// shorter searches for a title and, while the store finds nothing, for fewer of its words. used is what was
// searched for in the end.
func shorter(q string, search func(string) ([]hit, error)) (items []hit, used string, err error) {
	words := slices.DeleteFunc(strings.Fields(q), func(w string) bool { return !reWords.MatchString(w) })
	tried := len(words) + 1
	for _, n := range []int{len(words), len(words) - 1, len(words) - 2, len(words) / 2, 2, 1} {
		if n < 1 || n >= tried {
			continue
		}
		if n < len(words) && !slices.ContainsFunc(words[:n], func(w string) bool {
			return len(w) > 2 && !smallWords[strings.ToLower(w)] || strings.ContainsAny(w, "0123456789")
		}) {
			break // "A" alone finds everything
		}
		tried, used = n, strings.Join(words[:n], " ")
		if items, err = search(used); err != nil || len(items) > 0 {
			break
		}
	}
	return items, used, err
}

func (l *Library) find(store, q string) ([]hit, string, error) {
	key := l.key("itch")
	switch store {
	case "":
		return findSteam(q)
	case "gog":
		if m := reGogLink.FindStringSubmatch(q); m != nil {
			return byAddress(q, "/"+m[1], strings.ReplaceAll(m[1], "_", " "), gogSearch)
		}
		return shorter(q, gogSearch)
	case "itch":
		search := func(term string) ([]hit, error) { return itchSearch(key, term) }
		if m := reItchLink.FindStringSubmatch(q); m != nil {
			if i, err := itchAddress(m[1], m[2]); err == nil {
				return []hit{i}, q, nil
			} else {
				log.Printf("itch.io page %s: %v", m[0], err)
			}
			items, _, err := byAddress(q, "/"+m[0], strings.ReplaceAll(m[2], "-", " "), search)
			if err == nil && len(items) == 0 {
				err = errItchPage
			}
			return items, q, err
		}
		return shorter(q, search)
	case "epic":
		if m := reEpicLink.FindStringSubmatch(q); m != nil {
			return byAddress(q, "/"+m[1], strings.ReplaceAll(m[1], "-", " "), epicSearch)
		}
		return shorter(q, epicSearch)
	}
	return nil, "", errors.New("Attic does not know this store")
}

// byAddress finds the page with a pasted address, by searching for the words in it.
func byAddress(q, end, words string, search func(string) ([]hit, error)) ([]hit, string, error) {
	items, _, err := shorter(words, func(term string) ([]hit, error) {
		items, err := search(term)
		return slices.DeleteFunc(items, func(i hit) bool { return !strings.HasSuffix(i.Page, end) }), err
	})
	return items, q, err
}

// describe tells about one game in a store and stores its cover for a title.
func (l *Library) describe(store, key string, id int, ref string) (m *Meta, err error) {
	var cover string
	switch store {
	case "":
		return l.details(key, id)
	case "gog":
		m, cover, err = gogGame(id)
	case "itch":
		m, cover, err = itchGame(l.key("itch"), id)
	case "epic":
		m, cover, err = epicGame(ref)
		id = epicNumber(ref)
	default:
		err = errors.New("Attic does not know this store")
	}
	if err != nil {
		return nil, err
	}
	m.AppID, m.Store = id, store
	if cover != "" {
		if err = download(cover, l.coverFile(key)); err != nil && !errors.Is(err, errNotFound) {
			return nil, err
		}
		m.Cover = err == nil
		m.Wide = m.Cover && isWide(l.coverFile(key))
	}
	return m, nil
}

// ---- GOG ----

func gogSearch(term string) (items []hit, err error) {
	var r struct {
		Products []struct {
			ID, Title, StoreLink, CoverHorizontal, ReleaseDate string
			Developers                                         []string
		}
	}
	q := url.Values{"limit": {"24"}, "order": {"desc:score"}, "productType": {"in:game,pack"}, "countryCode": {"US"}, "locale": {"en-US"}, "currencyCode": {"USD"}, "query": {"like:" + term}}
	if err = getJSON(gogCatalog+"/v1/catalog?"+q.Encode(), &r); err != nil {
		return nil, err
	}
	for _, p := range r.Products {
		id, _ := strconv.Atoi(p.ID)
		if id == 0 || !shares(term, p.Title) { // GOG fills up the list with games that only sound like it
			continue
		}
		items = append(items, hit{ID: id, Name: tidyMarks.Replace(p.Title), Image: reImage.ReplaceAllString(p.CoverHorizontal, "_product_tile_256.jpg"), Page: p.StoreLink, Note: facts(reYear.FindString(p.ReleaseDate), strings.Join(p.Developers, ", "))})
	}
	return items, nil
}

// shares tells whether a name has at least one of the words searched for. Small words count only when there is nothing else.
func shares(term, name string) bool {
	flat := func(s string) string {
		return strings.Join(reWords.FindAllString(strings.ToLower(plainLetters(s)), -1), "")
	}
	words := strings.Fields(term)
	if big := slices.DeleteFunc(slices.Clone(words), func(w string) bool { return len(w) < 3 || smallWords[strings.ToLower(w)] }); len(big) > 0 {
		words = big
	}
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(flat(name), flat(w)) })
}

func facts(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), ", ")
}

func gogGame(id int) (*Meta, string, error) {
	type named struct{ Name string }
	var r struct {
		Description, Overview string
		Links                 struct{ Store, BoxArtImage struct{ Href string } } `json:"_links"`
		Embedded              struct {
			Product struct {
				Title, GlobalReleaseDate, GogReleaseDate string
			}
			Developers, Tags []named
		} `json:"_embedded"`
	}
	if err := getJSON(fmt.Sprintf("%s/v2/games/%d?locale=en-US", gogAPI, id), &r); err != nil {
		return nil, "", err
	}
	list := func(all []named) string {
		var s []string
		for _, x := range all {
			s = append(s, x.Name)
		}
		return strings.Join(s, ", ")
	}
	e, about := r.Embedded, r.Overview
	if about == "" {
		about = r.Description
	}
	year := reYear.FindString(e.Product.GlobalReleaseDate)
	if year == "" {
		year = reYear.FindString(e.Product.GogReleaseDate)
	}
	return &Meta{Name: tidyMarks.Replace(e.Product.Title), Page: r.Links.Store.Href, About: opening(about), Year: year, Studio: list(e.Developers), Genres: list(e.Tags)}, r.Links.BoxArtImage.Href, nil
}

// opening takes the first real paragraph of a store page as plain text, cut after a sentence.
func opening(page string) string {
	best := ""
	for _, p := range strings.Split(reLines.ReplaceAllString(page, "\n"), "\n") {
		p = strings.Join(strings.Fields(html.UnescapeString(reTags.ReplaceAllString(p, " "))), " ")
		if len(p) > len(best) {
			best = p
		}
		if len(best) > 100 {
			break
		}
	}
	const most = 420
	if len(best) <= most {
		return best
	}
	if i := strings.LastIndex(best[:most], ". "); i > 100 {
		return best[:i+1]
	}
	return strings.ToValidUTF8(best[:strings.LastIndex(best[:most], " ")+1], "") + "…"
}

// ---- itch.io ----

// Keys open the user's accounts. They have files of their own, so that library.json can be shared.
func (l *Library) keyFile(of string) string { return filepath.Join(l.data, of+".key") }

func (l *Library) key(of string) string {
	b, _ := os.ReadFile(l.keyFile(of))
	return string(b)
}

// setKey keeps a key once its owner accepts it.
func (l *Library) setKey(of, key string) (err error) {
	if of != "itch" && of != "github" {
		return errors.New("Attic needs no key for this")
	}
	if key = strings.TrimSpace(key); key == "" {
		if err = os.Remove(l.keyFile(of)); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	} else {
		if of == "itch" {
			err = itchGet(key, "/profile", nil, &struct{}{})
		} else {
			_, err = latest(key)
		}
		if err == nil {
			err = os.WriteFile(l.keyFile(of), []byte(key), 0o600)
		}
	}
	if of == "github" && err == nil {
		err = l.lookForUpdate()
		if key == "" && errors.Is(err, errGitHubKey) {
			err = nil // as expected without one
		}
	}
	l.mu.Lock()
	l.touch()
	l.mu.Unlock()
	return err
}

type itchEntry struct {
	ID        int
	URL       string
	Title     string
	Text      string `json:"short_text"`
	Kind      string `json:"classification"`
	Cover     string `json:"cover_url"`
	Still     string `json:"still_cover_url"` // when the cover moves
	Published string `json:"published_at"`
	User      struct {
		Name  string `json:"display_name"`
		Login string `json:"username"`
	}
}

func (e itchEntry) maker() string {
	if e.User.Name != "" {
		return e.User.Name
	}
	if e.User.Login != "" {
		return e.User.Login
	}
	if m := reItchLink.FindStringSubmatch(e.URL); m != nil {
		return m[1]
	}
	return ""
}

func (e itchEntry) image() string {
	if e.Still != "" {
		return e.Still
	}
	return e.Cover
}

// itchGet asks the interface that itch.io offers to programs. Their website refuses programs, so Attic leaves it alone.
func itchGet(key, path string, q url.Values, v any) error {
	r, err := http.NewRequest("GET", itchAPI+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Accept", "application/vnd.itch.v2")
	r.Header.Set("User-Agent", "Attic")
	a, err := client.Do(r)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, 8<<20))
	if err != nil {
		return err
	}
	var e struct{ Errors []string }
	json.Unmarshal(b, &e)
	switch said := strings.Join(e.Errors, ", "); {
	case a.StatusCode == 401, a.StatusCode == 403, strings.Contains(said, "key"):
		return errItchKey
	case said != "":
		return errors.New(said)
	case a.StatusCode != 200:
		return fmt.Errorf("%s answered %s", r.URL.Host, a.Status)
	}
	return json.Unmarshal(b, v)
}

func itchSearch(key, term string) (items []hit, err error) {
	if key == "" {
		return nil, errors.New("itch.io needs a key")
	}
	var r struct{ Games []itchEntry }
	if err = itchGet(key, "/search/games", url.Values{"query": {term}}, &r); err != nil {
		return nil, err
	}
	for _, e := range r.Games {
		if slices.Contains([]string{"assets", "soundtrack", "comic", "book", "physical_game"}, e.Kind) {
			continue
		}
		items = append(items, hit{ID: e.ID, Name: e.Title, Image: e.image(), Page: e.URL, Note: facts(reYear.FindString(e.Published), e.maker())})
	}
	return items, nil
}

// itchAddress reads one page the user pasted. The search leaves out many adult games, and their pages still work.
func itchAddress(user, game string) (i hit, err error) {
	var r struct {
		ID      int
		Title   string
		Cover   string `json:"cover_image"`
		Authors []struct{ Name string }
	}
	if err = getJSON(fmt.Sprintf(itchPage, user, game), &r); err != nil {
		return i, err
	}
	if r.ID == 0 || r.Title == "" {
		return i, errNotFound
	}
	i = hit{ID: r.ID, Name: r.Title, Image: r.Cover, Page: fmt.Sprintf("https://%s.itch.io/%s", user, game), Note: user}
	if len(r.Authors) > 0 && r.Authors[0].Name != "" {
		i.Note = r.Authors[0].Name
	}
	return i, nil
}

func itchGame(key string, id int) (*Meta, string, error) {
	var r struct{ Game itchEntry }
	if err := itchGet(key, fmt.Sprintf("/games/%d", id), nil, &r); err != nil {
		return nil, "", err
	}
	e := r.Game
	return &Meta{Name: e.Title, Page: e.URL, About: e.Text, Year: reYear.FindString(e.Published), Studio: e.maker()}, e.image(), nil
}

// ---- Epic Games ----

type epicEntry struct {
	ID, Namespace, Title, Description, ReleaseDate, OfferType, ProductSlug string
	DeveloperDisplayName, PublisherDisplayName                             string
	KeyImages                                                              []struct{ Type, URL string }
	OfferMappings                                                          []struct{ PageSlug string }
	CatalogNs                                                              struct{ Mappings []struct{ PageSlug string } }
	Tags                                                                   []struct{ Name, GroupName string }
}

const epicFields = `{ id namespace title description releaseDate offerType productSlug developerDisplayName publisherDisplayName
	keyImages { type url } offerMappings { pageSlug } catalogNs { mappings(pageType: "productHome") { pageSlug } } tags { name groupName } }`

// epicNumber stands in for the number that Epic's entries don't have. It is small enough for a page to count with.
func epicNumber(ref string) int {
	h := fnv.New64a()
	h.Write([]byte(ref))
	return int(h.Sum64() >> 12)
}

func (e epicEntry) ref() string { return e.Namespace + "/" + e.ID }

func (e epicEntry) maker() string {
	if e.DeveloperDisplayName != "" {
		return e.DeveloperDisplayName
	}
	return e.PublisherDisplayName
}

func (e epicEntry) page() string {
	slug, kind := strings.TrimSuffix(e.ProductSlug, "/home"), "p"
	if len(e.CatalogNs.Mappings) > 0 {
		slug = e.CatalogNs.Mappings[0].PageSlug
	}
	if len(e.OfferMappings) > 0 {
		slug = e.OfferMappings[0].PageSlug
	}
	if strings.HasSuffix(e.OfferType, "BUNDLE") {
		kind = "bundles"
	}
	if slug == "" || slug == "[]" {
		return "https://store.epicgames.com/en-US/browse?q=" + url.QueryEscape(e.Title)
	}
	return "https://store.epicgames.com/en-US/" + kind + "/" + slug
}

// image takes the first of some kinds of picture, in the size asked for.
func (e epicEntry) image(size string, kinds ...string) string {
	for _, k := range kinds {
		for _, i := range e.KeyImages {
			if i.Type == k && strings.HasPrefix(i.URL, "https://") {
				return i.URL + "?resize=1&quality=medium&" + size
			}
		}
	}
	return ""
}

func epicAsk(query string, vars map[string]any, v any) error {
	b, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	r, err := http.NewRequest("POST", epicStore, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "Attic")
	a, err := client.Do(r)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	if a.StatusCode != 200 {
		return fmt.Errorf("%s answered %s", r.URL.Host, a.Status)
	}
	return json.NewDecoder(io.LimitReader(a.Body, 8<<20)).Decode(v)
}

func epicSearch(term string) (items []hit, err error) {
	var r struct {
		Data struct {
			Catalog struct {
				SearchStore *struct{ Elements []epicEntry }
			}
		}
	}
	err = epicAsk(`query find($term: String!) { Catalog { searchStore(keywords: $term, category: "games/edition/base|bundles/games|games/edition",
		country: "US", locale: "en-US", count: 24, sortBy: "relevancy", sortDir: "DESC") { elements `+epicFields+` } } }`, map[string]any{"term": term}, &r)
	if err != nil {
		return nil, err
	}
	found := r.Data.Catalog.SearchStore
	if found == nil {
		return nil, errors.New("the answer holds no search result")
	}
	for _, e := range found.Elements {
		if !shares(term, e.Title) { // Epic guesses at misspelled words
			continue
		}
		items = append(items, hit{ID: epicNumber(e.ref()), Ref: e.ref(), Name: tidyMarks.Replace(e.Title), Image: e.image("w=240&h=135", "OfferImageWide", "DieselStoreFrontWide", "Thumbnail", "OfferImageTall"), Page: e.page(), Note: facts(e.year(), e.maker())})
	}
	return items, nil
}

// year leaves out the placeholder that games without a date have.
func (e epicEntry) year() string {
	if y := reYear.FindString(e.ReleaseDate); y != "2099" {
		return y
	}
	return ""
}

func epicGame(ref string) (*Meta, string, error) {
	namespace, id, _ := strings.Cut(ref, "/")
	var r struct {
		Data struct {
			Catalog struct{ CatalogOffer *epicEntry }
		}
	}
	err := epicAsk(`query one($namespace: String!, $id: String!) { Catalog { catalogOffer(namespace: $namespace, id: $id, locale: "en-US") `+epicFields+` } }`, map[string]any{"namespace": namespace, "id": id}, &r)
	if err != nil {
		return nil, "", err
	}
	e := r.Data.Catalog.CatalogOffer
	if e == nil {
		return nil, "", errors.New("it does not show this game")
	}
	var genres []string
	for _, t := range e.Tags {
		if t.GroupName == "genre" {
			genres = append(genres, t.Name)
		}
	}
	about := e.Description
	if about == e.Title {
		about = "" // some pages have no text
	}
	return &Meta{Name: tidyMarks.Replace(e.Title), Page: e.page(), About: about, Year: e.year(), Studio: e.maker(), Genres: strings.Join(genres, ", ")}, e.image("w=600&h=800", "OfferImageTall", "DieselStoreFrontTall", "Thumbnail", "OfferImageWide"), nil
}
