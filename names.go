package main

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Name is what a messy folder or file name turns into.
type Name struct {
	Title    string
	Version  string
	Platform string // "windows", "linux", "mac" or ""
	Update   bool   // a patch for another release, not a full game
}

var (
	reBracket  = regexp.MustCompile(`[\[({][^\])}]*[\])}]`)
	reVersion  = regexp.MustCompile(`(?i)[ .\-\[(]+(v(?:er(?:sion)?)?[ .\-]?\d+(?:[.\-_]\d+)*[a-z]{0,3}\d*|(?:build[ .]?|b)?\d+(?:\.\d+)+[a-z]{0,3}\d{0,3}(?:-\d+)?|\d+(?:-\d+){2,})(?:$|[ .\-\])])`)
	reBuild    = regexp.MustCompile(`(?i)[ .\-(]+(?:build(?:[ .]?id)?[ ._]?|b|cs)(\d{4,})(?:$|[ .\-)])`)
	reID       = regexp.MustCompile(`[ .\-]+(\d{5,})$`)
	reCommit   = regexp.MustCompile(`[ .\-]+([0-9a-f]{7,12})(?:$|[ .\-])`)
	reMarker   = regexp.MustCompile(`(?i)[ .\-]+(?:update|hotfix|hf|incl|repack|multi\d+|x64|x86|x86_64|amd64|win|win32|win64|windows|linux|linux32|linux64|mac|macos|osx|64bit|32bit|gog|drm[ .\-]?free|portable|early[ .]access|rc\d+|plus \d+ trainer|trainer|\+(?:[ .]\w+)?[ .]dlcs?)(?:$|[ .\-])`)
	reTag      = regexp.MustCompile(`^(.{2,})-([A-Za-z0-9]{3,})$`)
	reLead     = regexp.MustCompile(`(?i)^(?:(?:setup|gog)[ .\-]+|(?:pcgame|game)-)`)
	reWindows  = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:windows|win|win32|win64)(?:$|[^a-z0-9])`)
	reLinux    = regexp.MustCompile(`(?i)(?:^|[^a-z])linux(?:$|[^a-z])`)
	reMac      = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:mac|macos|osx)(?:$|[^a-z])`)
	reSpaces   = regexp.MustCompile(`\s+`)
	reEdition  = regexp.MustCompile(`(?i)[ :\-]+(?:the )?(?:game of the year |\w+ )?edition$`)
	smallWords = map[string]bool{"a": true, "an": true, "and": true, "at": true, "by": true, "for": true, "in": true, "of": true, "on": true, "or": true, "the": true, "to": true, "with": true}

	// A patch, a trainer or a lone DLC belongs to a game but is not one. "Update 119" and "hotfix_(123)" are full games.
	reUpdate = regexp.MustCompile(`(?i)(?:^|[ .\-])(?:(?:update|hotfix|patch)[ .]v[ .]?\d|trainer(?:$|[ .\-]))`)
	reDLC    = regexp.MustCompile(`(?i)^(.{2,}) DLC(?: \w+)?$`)
	rePatch  = regexp.MustCompile(`(?i)^(.{2,}) (?:patch|trainer|plus \d+)$`)
	rePatchN = regexp.MustCompile(`(?i)[ .\-](?:update|patch) (\d+)$`)

	// Names that use underscores for everything, also inside the version: "frog_tale_0_14_3_83841".
	reUnderID   = regexp.MustCompile(`_\d{5,}$`)
	reUnderVer  = regexp.MustCompile(`(?i)_(?:v|ver|version|release)?_?(\d{1,6}(?:_\d{1,6}(?:[a-z]\d{0,2})?)+)(?:_|$)`)
	reUnderPart = regexp.MustCompile(`([a-z])_(s|t|re|ll|ve)_`)
	reGlued     = regexp.MustCompile(`(\d[a-z]?)gog(_|$)`)
	reGluedOS   = regexp.MustCompile(`([a-z])(Linux|Windows|MacOS)([_\-. ]|$)`)
	reTM        = regexp.MustCompile(`\b([a-z]{4,})tm\b`)
	reTail      = regexp.MustCompile(`^(.{2,}?)[ \-]+(\d{4,}[a-z]?(?:-\w+)*)$`)
	reTailShort = regexp.MustCompile(`^(.{2,}) (\d{1,3})$`)
	reGogID     = regexp.MustCompile(`_\(\d{4,6}\)$`)
	reSequel    = regexp.MustCompile(`(\pL{3})([2-9])$`)
	reRoman     = regexp.MustCompile(`^(?:ii|iii|iv|vi|vii|viii|ix|xi|xii)$`)
)

// parseName turns a release name into a title plus what the rest of the name says.
// The title is everything before the first marker (a version, build, platform word, and so on).
func parseName(raw string) Name {
	var n Name
	s := strings.TrimSpace(raw)
	setup := strings.HasPrefix(strings.ToLower(s), "setup_")
	under := strings.Contains(s, "_") && !strings.Contains(s, " ")
	s = reGluedOS.ReplaceAllString(s, "$1 $2$3")
	if under {
		s = reGlued.ReplaceAllString(s, "$1 gog$2")
		s = reUnderPart.ReplaceAllString(s, "$1'${2}_")
		bare := s
		for _, w := range []string{"_windows", "_linux"} {
			bare = strings.TrimSuffix(bare, w)
		}
		if m := reUnderVer.FindStringSubmatchIndex(reUnderID.ReplaceAllString(bare, "")); m != nil {
			s = s[:m[0]] + " v" + strings.ReplaceAll(s[m[2]:m[3]], "_", ".") + " " + s[m[3]:]
		}
	}
	s = strings.ReplaceAll(s, "_", " ")
	switch {
	case reLinux.MatchString(s):
		n.Platform = "linux"
	case reMac.MatchString(s):
		n.Platform = "mac"
	case reWindows.MatchString(s):
		n.Platform = "windows"
	}
	n.Update = reUpdate.MatchString(s)

	s = reLead.ReplaceAllString(s, "")
	cut := len(s)
	mark := func(i int) {
		if i > 0 && i < cut {
			cut = i
		}
	}
	if m := reVersion.FindStringSubmatchIndex(s); m != nil {
		n.Version = strings.TrimLeft(strings.ToLower(s[m[2]:m[3]]), "version build .-")
		mark(m[0])
	} else if m := rePatchN.FindStringSubmatchIndex(s); m != nil {
		n.Version = s[m[2]:m[3]]
		mark(m[0])
	}
	if m := reBuild.FindStringSubmatchIndex(s); m != nil {
		if n.Version == "" {
			n.Version = "build " + s[m[2]:m[3]]
		}
		mark(m[0])
	}
	if m := reMarker.FindStringIndex(s); m != nil {
		mark(m[0])
	}
	if m := reCommit.FindStringSubmatchIndex(s); m != nil {
		if h := s[m[2]:m[3]]; strings.ContainsAny(h, "0123456789") && strings.ContainsAny(h, "abcdef") {
			mark(m[0])
		}
	}
	t := strings.TrimRight(reBracket.ReplaceAllString(s[:cut], " "), " .-")
	if m := reID.FindStringSubmatchIndex(t); m != nil {
		switch id := t[m[2]:m[3]]; {
		case n.Version != "":
		case under && reGogID.MatchString(raw): // the store's own number follows, so this is the version
			n.Version = id
		case len(id) >= 7:
			n.Version = "build " + id
		}
		t = t[:m[0]]
	}
	// A trailing "-TAG" only counts when it does not look like a word, so "Half-Life" survives.
	if m := reTag.FindStringSubmatch(t); m != nil && (upperCount(m[2]) >= 2 || len(m[2]) >= 5 && hasBoth(m[2])) {
		t = m[1]
	}
	if under {
		t = strings.TrimSuffix(t, " en") // "frogtale_en_5_069"
	}
	if under && n.Version == "" {
		m := reTail.FindStringSubmatch(t)
		if m != nil && (len(m[2]) > 4 || m[2][:2] != "19" && m[2][:2] != "20" && m[2][:2] != "21") {
			t, n.Version = m[1], m[2]
		} else if m = reTailShort.FindStringSubmatch(t); m != nil && setup && reGogID.MatchString(raw) {
			t, n.Version = m[1], m[2] // these installers always name a version: "setup_lamp_keeper_7_(12345)"
		}
	}
	if !strings.Contains(strings.TrimSpace(t), " ") {
		t = strings.ReplaceAll(t, ".", " ")
		if t == strings.ToLower(t) {
			t = strings.ReplaceAll(t, "-", " ")
		}
	}
	t = strings.Trim(reSpaces.ReplaceAllString(t, " "), " .-")
	if !strings.Contains(t, " ") {
		t = reSequel.ReplaceAllString(splitCamel(t), "$1 $2")
	}
	if t == strings.ToLower(t) {
		if w := strings.Fields(t); under && len(w)%2 == 0 && strings.Join(w[:len(w)/2], " ") == strings.Join(w[len(w)/2:], " ") {
			t = strings.Join(w[:len(w)/2], " ") // "umber_umber-1.5.0"
		}
		t = titleCase(reTM.ReplaceAllString(t, "$1"))
	}
	if m := reDLC.FindStringSubmatch(t); m != nil {
		t, n.Update = m[1], true
	}
	if m := rePatch.FindStringSubmatch(t); m != nil && n.Version != "" {
		t = m[1]
	}
	if t == "" {
		t = strings.TrimSpace(raw)
	}
	n.Title = t
	return n
}

func hasBoth(s string) bool {
	return strings.ContainsAny(s, "0123456789") && strings.IndexFunc(s, unicode.IsLetter) >= 0
}

func upperCount(s string) (n int) {
	for _, r := range s {
		if unicode.IsUpper(r) {
			n++
		}
	}
	return
}

func splitCamel(s string) string {
	var b strings.Builder
	var prev rune
	for _, r := range s {
		if unicode.IsUpper(r) && unicode.IsLower(prev) {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

func titleCase(s string) string {
	w := strings.Fields(s)
	for i, x := range w {
		if i > 0 && smallWords[x] && w[i-1] != "-" {
			continue
		}
		r := []rune(x)
		r[0] = unicode.ToUpper(r[0])
		if reRoman.MatchString(x) {
			r = []rune(strings.ToUpper(x))
		}
		w[i] = string(r)
	}
	return strings.Join(w, " ")
}

// titleKey is what two spellings of one game have in common.
func titleKey(title string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.ReplaceAll(title, "&", "and")) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return strings.ToLower(title)
	}
	return b.String()
}

var reDigits = regexp.MustCompile(`\d+`)

// versionLess compares versions number by number, so 1.10 is newer than 1.9.
func versionLess(a, b string) bool {
	x, y := reDigits.FindAllString(a, -1), reDigits.FindAllString(b, -1)
	for i := range max(len(x), len(y)) {
		s, t := "0", "0" // so 1.0 and 1.0.0 are the same
		if i < len(x) {
			s = x[i]
		}
		if i < len(y) {
			t = y[i]
		}
		p, _ := strconv.Atoi(s)
		q, _ := strconv.Atoi(t)
		if p == q {
			continue
		}
		if len(s) != len(t) && (s[0] == '0' || t[0] == '0') {
			return s < t // a leading zero makes it a decimal: 1.092 is older than 1.11
		}
		return p < q
	}
	return false
}
