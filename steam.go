package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
)

var (
	steamAPI    = "https://store.steampowered.com"
	steamImages = "https://shared.akamai.steamstatic.com/store_item_assets/"
	steamWeb    = "https://api.steampowered.com"
	steamPause  = 1600 * time.Millisecond // the store allows about 200 lookups in five minutes
	client      = &http.Client{Timeout: 20 * time.Second}
	reYear      = regexp.MustCompile(`\d{4}`)
	errNotFound = errors.New("not found")
)

// startCovers looks up every title that has not been looked up yet. Only titles leave this computer.
func (l *Library) startCovers() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.covers.Active {
		return
	}
	first := map[string]int{} // what can be played comes first, then the shelf from left to right
	names := map[string]string{}
	var todo []string
	for _, c := range l.Copies {
		k := titleKey(c.title())
		if l.Meta[k] != nil || c.Hidden {
			continue
		}
		if names[k] == "" {
			todo = append(todo, k)
		}
		if t := c.title(); len(t) > len(names[k]) || len(t) == len(names[k]) && t < names[k] {
			names[k] = t // of two spellings, the store knows the one with its spaces
		}
		if c.Source == "local" || c.Dir != "" {
			first[k] = -1
		}
	}
	wide, bare := map[string]int{}, map[int]bool{}
	for k, m := range l.Meta {
		if m.Wide && m.Store == "" {
			wide[k] = m.AppID
		}
		if m.AppID != 0 && m.Store == "" && len(m.Tags) == 0 {
			bare[m.AppID] = true
		}
	}
	if len(todo)+len(wide)+len(bare) == 0 {
		return
	}
	sort.Slice(todo, func(i, j int) bool {
		if a, b := first[todo[i]], first[todo[j]]; a != b {
			return a < b
		}
		return todo[i] < todo[j]
	})
	l.covers = Progress{Active: true, Total: len(todo) + len(wide)}
	go func() {
		l.findLabels(bare)
		l.findPortraits(wide)
		failures := 0
		for _, k := range todo {
			title := names[k]
			l.mu.Lock()
			settled := l.Meta[k] != nil // the user was faster
			if settled {
				l.covers.Done++
			}
			l.mu.Unlock()
			if settled {
				continue
			}
			m, err := l.lookup(k, title)
			if err != nil {
				log.Printf("steam %q: %v", title, err)
				failures++
			} else {
				failures = 0
			}
			l.mu.Lock()
			if err == nil && l.Meta[k] == nil {
				l.Meta[k] = m // an empty Meta records that Steam has no such game
			}
			l.covers.Done++
			l.covers.Note = title
			stop := failures >= 5 || !l.Settings.Steam
			l.touch()
			l.mu.Unlock()
			if stop { // offline or refused: the next scan tries again
				break
			}
			time.Sleep(steamPause)
		}
		l.mu.Lock()
		l.covers = Progress{}
		l.mu.Unlock()
		l.lookForSaves()
	}()
}

func (l *Library) lookup(key, title string) (*Meta, error) {
	id, name, near, err := matchSteam(title)
	if err == nil && id == 0 {
		if short := reEdition.ReplaceAllString(title, ""); short != title {
			id, name, near, err = matchSteam(short)
		}
	}
	if err != nil || id == 0 {
		return &Meta{}, err
	}
	m, err := l.details(key, id)
	if err != nil {
		return nil, err
	}
	m.Name, m.Near = tidyMarks.Replace(name), near
	return m, nil
}

// details describes one Steam game and stores its cover for a title.
func (l *Library) details(key string, id int) (*Meta, error) {
	m := &Meta{AppID: id}
	var d map[string]struct {
		Data struct {
			Name       string
			Short      string   `json:"short_description"`
			Header     string   `json:"header_image"`
			Developers []string `json:"developers"`
			Genres     []struct{ Description string }
			Release    struct{ Date string } `json:"release_date"`
			Content    struct{ IDs []int }   `json:"content_descriptors"`
		}
	}
	if err := getJSON(fmt.Sprintf("%s/api/appdetails?appids=%d&l=en", steamAPI, id), &d); err != nil {
		return nil, err
	}
	x := d[fmt.Sprint(id)].Data
	m.Name, m.Adult = tidyMarks.Replace(x.Name), adultOnly(x.Content.IDs)
	m.About, m.Year, m.Studio = html.UnescapeString(x.Short), reYear.FindString(x.Release.Date), strings.Join(x.Developers, ", ")
	var g []string
	for _, v := range x.Genres {
		g = append(g, v.Description)
	}
	m.Genres = strings.Join(g, ", ")
	at, err := storeItems([]int{id})
	if err != nil {
		log.Printf("steam tags and portrait of %q: %v", m.Name, err) // startCovers tries again next time
	}
	m.Tags = l.tagNames(at[id].tags)
	err = download(fmt.Sprintf("%ssteam/apps/%d/library_600x900.jpg", steamImages, id), l.coverFile(key))
	if errors.Is(err, errNotFound) { // newer games have it at an address that only the store knows
		for _, u := range []string{at[id].portrait, x.Header} {
			if err = errNotFound; u != "" {
				err = download(u, l.coverFile(key))
			}
			if !errors.Is(err, errNotFound) {
				break
			}
		}
	}
	if err != nil && !errors.Is(err, errNotFound) {
		return nil, err
	}
	m.Cover = err == nil
	m.Wide = m.Cover && isWide(l.coverFile(key))
	return m, nil
}

type storeItem struct {
	portrait string // address of the portrait cover
	adult    bool
	tags     []int
}

// adultOnly looks for "adult only sexual content" and "frequent nudity or sexual content". The other labels
// are for violence and for games such as The Witcher 3.
func adultOnly(labels []int) bool { return slices.Contains(labels, 3) || slices.Contains(labels, 4) }

// storeItems asks the store about several games at once.
func storeItems(ids []int) (map[int]storeItem, error) {
	type ref struct {
		AppID int `json:"appid"`
	}
	var q struct {
		IDs     []ref `json:"ids"`
		Context struct {
			Language string `json:"language"`
			Country  string `json:"country_code"`
		} `json:"context"`
		Want struct {
			Assets bool `json:"include_assets"`
			Tags   int  `json:"include_tag_count"`
		} `json:"data_request"`
	}
	for _, id := range ids {
		q.IDs = append(q.IDs, ref{id})
	}
	q.Context.Language, q.Context.Country, q.Want.Assets, q.Want.Tags = "english", "US", true, 20 // it never gives more
	b, _ := json.Marshal(q)
	var r struct {
		Response struct {
			Items []struct {
				AppID  int   `json:"appid"`
				Labels []int `json:"content_descriptorids"`
				Tags   []int `json:"tagids"`
				Assets struct {
					Format  string `json:"asset_url_format"`
					Capsule string `json:"library_capsule"`
				}
			} `json:"store_items"`
		}
	}
	if err := getJSON(steamWeb+"/IStoreBrowseService/GetItems/v1/?input_json="+url.QueryEscape(string(b)), &r); err != nil {
		return nil, err
	}
	at := map[int]storeItem{}
	for _, i := range r.Response.Items {
		x := storeItem{adult: adultOnly(i.Labels), tags: i.Tags}
		if a := i.Assets; a.Format != "" && a.Capsule != "" {
			x.portrait = steamImages + strings.ReplaceAll(a.Format, "${FILENAME}", a.Capsule)
		}
		at[i.AppID] = x
	}
	return at, nil
}

// tagNames gives the names of Steam's numbered tags. It asks for the list of names once.
func (l *Library) tagNames(ids []int) (names []string) {
	l.mu.Lock()
	known := l.steamTags
	l.mu.Unlock()
	if known == nil && len(ids) > 0 {
		var r struct {
			Response struct {
				Tags []struct {
					ID   int `json:"tagid"`
					Name string
				}
			}
		}
		if err := getJSON(steamWeb+"/IStoreService/GetTagList/v1/?language=english", &r); err != nil {
			log.Printf("steam tag names: %v", err)
			return nil
		}
		known = map[int]string{}
		for _, t := range r.Response.Tags {
			known[t.ID] = t.Name
		}
		l.mu.Lock()
		l.steamTags = known
		l.mu.Unlock()
	}
	for _, id := range ids {
		if known[id] != "" {
			names = append(names, known[id])
		}
	}
	return names
}

// findLabels gives matches without tags their tags, and Steam's adult label. They are from before Attic
// asked for these, or Steam could not be reached then.
func (l *Library) findLabels(bare map[int]bool) {
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(bare)), 40) {
		at, err := storeItems(ids)
		if err != nil {
			log.Printf("steam labels: %v", err)
			return
		}
		tags := map[int][]string{}
		for id, x := range at {
			tags[id] = l.tagNames(x.tags)
		}
		l.mu.Lock()
		for _, m := range l.Meta {
			if x, ok := at[m.AppID]; ok && m.Store == "" {
				m.Adult, m.Tags = m.Adult || x.adult, tags[m.AppID]
			}
		}
		l.touch()
		l.mu.Unlock()
	}
}

// findPortraits replaces wide pictures with portrait covers, where Steam has them.
func (l *Library) findPortraits(wide map[string]int) {
	for keys := range slices.Chunk(slices.Sorted(maps.Keys(wide)), 40) {
		var ids []int
		for _, k := range keys {
			ids = append(ids, wide[k])
		}
		at, err := storeItems(ids)
		if err != nil {
			log.Printf("steam portraits: %v", err)
		}
		for _, k := range keys {
			err := errNotFound
			if u := at[wide[k]].portrait; u != "" {
				err = download(u, l.coverFile(k))
			}
			l.mu.Lock()
			if m := l.Meta[k]; err == nil && m != nil && m.AppID == wide[k] && m.Store == "" {
				m.Wide = isWide(l.coverFile(k))
			}
			l.covers.Done++
			l.touch()
			l.mu.Unlock()
		}
	}
}

func isWide(file string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	c, _, err := image.DecodeConfig(f)
	return err == nil && c.Width > c.Height
}

func (l *Library) coverFile(key string) string {
	return filepath.Join(l.data, "covers", safeDir(key)+".jpg")
}

func storeSearch(term string) (items []hit, err error) {
	var r struct {
		Items []struct {
			Type, Name string
			ID         int
			Image      string `json:"tiny_image"`
		}
	}
	err = getJSON(steamAPI+"/api/storesearch/?cc=us&l=en&term="+url.QueryEscape(term), &r)
	for _, i := range r.Items {
		if i.Type == "app" {
			items = append(items, hit{ID: i.ID, Name: tidyMarks.Replace(i.Name), Image: i.Image})
		}
	}
	return items, err
}

// findSteam searches for the user, who picks from the result. The store wants every word to match.
func findSteam(q string) (items []hit, used string, err error) {
	m := reAppLink.FindStringSubmatch(q)
	if m == nil {
		return shorter(q, storeSearch)
	}
	id, _ := strconv.Atoi(m[1])
	var d map[string]struct {
		Data struct{ Name, Capsule_image string }
	}
	if err := getJSON(fmt.Sprintf("%s/api/appdetails?appids=%d&l=en", steamAPI, id), &d); err != nil {
		return nil, "", err
	}
	if x := d[m[1]].Data; x.Name != "" {
		items = append(items, hit{ID: id, Name: tidyMarks.Replace(x.Name), Image: x.Capsule_image})
	}
	return items, q, nil
}

// sameGame lists the titles of every copy that is shown as one game with c. The caller holds the lock.
func (l *Library) sameGame(c *Copy) []string {
	key, seen := l.groupKeys(), map[string]bool{}
	for _, x := range l.Copies {
		if key(x) == key(c) {
			seen[titleKey(x.title())] = true
		}
	}
	return slices.Collect(maps.Keys(seen))
}

// match links a game to the store page the user picked.
func (l *Library) match(copyID, store string, id int, ref string) error {
	l.mu.Lock()
	c := l.Copies[copyID]
	if c == nil {
		l.mu.Unlock()
		return errors.New("this game is no longer in the library")
	}
	keys := l.sameGame(c)
	l.mu.Unlock()
	found := map[string]*Meta{}
	for _, k := range keys {
		m, err := l.describe(store, k, id, ref)
		if err != nil {
			return fmt.Errorf("%s did not answer: %w", storeNames[store], err)
		}
		if m.Name == "" {
			return fmt.Errorf("%s does not show this game", storeNames[store])
		}
		m.Chosen, found[k] = true, m
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	maps.Copy(l.Meta, found)
	l.touch()
	return nil
}

// matchSteam takes the closest acceptable result. near means the names differ, so the page can say so.
func matchSteam(title string) (id int, name string, near bool, err error) {
	items, err := storeSearch(strings.ReplaceAll(title, " - ", " ")) // the store finds nothing for a lone hyphen
	if err != nil {
		return 0, "", false, err
	}
	title = plainLetters(title)
	want := titleKey(title)
	for _, same := range []func(string) bool{
		func(n string) bool { return titleKey(n) == want },
		func(n string) bool { return titleKey(reEdition.ReplaceAllString(n, "")) == want },
		func(n string) bool { near = true; return nearTitle(title, n) },
	} {
		for _, i := range items {
			if same(plainLetters(i.Name)) {
				return i.ID, i.Name, near, nil
			}
		}
	}
	return 0, "", false, nil
}

var (
	tidyMarks  = strings.NewReplacer(" ™ :", ":", "™", "", "®", "", "©", "", "’", "'")
	reAddOn    = regexp.MustCompile(`(?i)\b(soundtrack|demo|pack|upgrade|season pass|artbook|art book|playtest|bonus|supporter)\b`)
	reSubtitle = regexp.MustCompile(`(?:: | [-–] )`)
	reWords    = regexp.MustCompile(`[\p{L}\p{N}]+`)
	reAppLink  = regexp.MustCompile(`/app/(\d+)`)
	reAccents  = regexp.MustCompile(`\p{Mn}`)
)

const matching = 3 // the version of what Meta and the links hold; openLibrary brings an older one up to date

// plainLetters drops accents: folder names rarely have the ones Steam uses, as in Ragnarök.
func plainLetters(s string) string { return reAccents.ReplaceAllString(norm.NFD.String(s), "") }

// nearTitle accepts two differences: a missing subtitle, or one extra word besides small ones.
// Short titles match too many games by accident, so they get no such freedom.
func nearTitle(want, got string) bool {
	if reAddOn.MatchString(got) && !reAddOn.MatchString(want) {
		return false
	}
	words := func(s string) []string {
		return reWords.FindAllString(strings.ToLower(strings.NewReplacer("'", "", "’", "", "&", " and ").Replace(s)), -1)
	}
	w := words(want)
	if len(w) < 2 {
		return false
	}
	if cut := reSubtitle.FindStringIndex(got); cut != nil && titleKey(got[:cut[0]]) == titleKey(want) {
		return true
	}
	if len(w) < 3 {
		return false
	}
	left := map[string]int{}
	for _, x := range words(got) {
		left[x]++
	}
	for _, x := range w {
		if left[x] == 0 && !smallWords[x] {
			return false
		}
		left[x]--
	}
	extra := 0
	for x, n := range left {
		if n > 0 && !smallWords[x] {
			extra += n
		}
	}
	return extra <= 1
}

func get(u string) (*http.Response, error) {
	r, err := client.Get(u)
	if err != nil {
		return nil, err
	}
	if r.StatusCode != 200 {
		r.Body.Close()
		if r.StatusCode == 404 {
			return nil, errNotFound
		}
		return nil, fmt.Errorf("%s answered %s", r.Request.URL.Host, r.Status)
	}
	return r, nil
}

func getJSON(u string, v any) error {
	r, err := get(u)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(v)
}

func download(u, to string) error {
	r, err := get(u)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return err
	}
	if !strings.HasPrefix(http.DetectContentType(b), "image/") {
		return errNotFound
	}
	return os.WriteFile(to, b, 0o644)
}
