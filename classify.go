package main

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

// Target is a file inside a game that could start it.
type Target struct {
	Path  string `json:"path"`
	OS    string `json:"os"`
	score int
}

// Contents is what the file list of a game tells us, without unpacking anything.
type Contents struct {
	Kind      string // "portable", "installer", "disc" or "unknown"
	Platforms []string
	Targets   []Target
	Files     int
	Size      int64
}

var (
	reSetup    = regexp.MustCompile(`(?i)^(setup|install|installer|autorun)([ ._\-].*)?\.(exe|msi|sh|bat)$|[ ._\-](setup|installer|install)([ ._\-].*)?\.(exe|msi|sh)$`)
	reNotGame  = regexp.MustCompile(`(?i)unins\d*|crash|redist|dxsetup|dxwebsetup|directx|dotnet|oalinst|physx|touchup|cleanup|subprocess|cefprocess|helper|reporter|activation|quicksfv|rapidcrc|^verify\b|\bffmpeg|^7za?\.exe|unitycrash|python|^notification_helper`)
	reNotDir   = regexp.MustCompile(`(?i)(^|/)(_?commonredist|_?redist|redistributables?|directx|support|dotnet|mono|jre|jdk|runtime|__installer|_?tools?|sdk)/`)
	reSideTool = regexp.MustCompile(`(?i)config|settings|server|editor|benchmark|launcher|dedicated|updater`)
	reDisc     = regexp.MustCompile(`(?i)\.(iso|img|nrg|mdf|cue|ccd)$`)
	reDocs     = regexp.MustCompile(`(?i)^(licen[sc]e|readme|copying|changelog|version|authors|notice|credits)`)
	reARM      = regexp.MustCompile(`(?i)arm64|aarch64`)
	re32       = regexp.MustCompile(`(?i)x86(?:[^_]|$)|win32|32-?bit|linux32`)
)

const makeselfSize = 5 << 20 // a .sh this large carries a payload, so it is an installer

func isSetup(name string, size int64) bool {
	return reSetup.MatchString(name) || isShell(name) && size > makeselfSize
}

func isShell(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".sh") }

// targetOS says which system starts a file, or "" when none does.
func targetOS(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".exe", ".bat", ".msi":
		return "windows"
	case ".x86_64", ".x86", ".sh", ".appimage":
		return "linux"
	case ".app", ".dmg", ".pkg":
		return "mac"
	}
	return ""
}

// classify works out what a game is and which file most likely starts it.
func classify(entries []Entry, title string) Contents {
	var c Contents
	key := titleKey(title)
	dirs := map[string]bool{}
	for _, e := range entries {
		for d := path.Dir(e.Name); d != "." && !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	apps := map[string]bool{}
	setup, disc := false, false
	setups := []Target{}
	shell := map[string]bool{} // folders with a .sh installer: the small ones next to it install add-ons
	for _, e := range entries {
		if isShell(e.Name) && e.Size > makeselfSize {
			shell[path.Dir(e.Name)] = true
		}
	}
	for _, e := range entries {
		if e.Mode.IsDir() {
			continue
		}
		c.Files++
		c.Size += e.Size
		if reDisc.MatchString(e.Name) {
			disc = true
		}
		// A Mac app is a folder: use its outermost ".app", never the binaries inside.
		if i := strings.Index(strings.ToLower(e.Name), ".app/"); i > 0 {
			app := e.Name[:i+4]
			if !apps[app] {
				apps[app] = true
				c.Targets = append(c.Targets, Target{app, "mac", 100 - 15*strings.Count(app, "/") + nameScore(path.Base(app), key)})
			}
			continue
		}
		base := path.Base(e.Name)
		os := targetOS(base)
		bare := os == "" && path.Ext(base) == "" && e.Mode&0o111 != 0 && e.Size > 4096 && !reDocs.MatchString(base)
		if bare {
			os = "linux" // an extensionless binary with its executable bit set
		}
		if os == "" {
			continue
		}
		if isSetup(base, e.Size) || isShell(base) && shell[path.Dir(e.Name)] {
			if !reNotDir.MatchString(e.Name) && !reNotGame.MatchString(base) {
				setup = true
				s := 105 - 15*strings.Count(e.Name, "/")
				if titleKey(parseName(strings.TrimSuffix(base, path.Ext(base))).Title) == key {
					s += 60 // the game itself, not one of the add-ons that come with it
				}
				setups = append(setups, Target{e.Name, os, s})
			}
			continue
		}
		s := 100 - 15*strings.Count(e.Name, "/") + nameScore(base, key)
		stem := strings.TrimSuffix(e.Name, path.Ext(e.Name))
		if dirs[stem+"_Data"] {
			s += 50 // Unity keeps the game's data next to its executable
		}
		if reNotGame.MatchString(base) || reNotDir.MatchString(e.Name) {
			s -= 300
		}
		if reSideTool.MatchString(base) {
			s -= 40
		}
		if bare {
			s -= 25
		}
		if reARM.MatchString(e.Name) {
			s -= 30
		}
		if re32.MatchString(e.Name) {
			s -= 10
		}
		switch strings.ToLower(path.Ext(base)) {
		case ".bat", ".msi":
			s -= 60
		}
		if e.Size > 1<<20 {
			s += 5
		}
		c.Targets = append(c.Targets, Target{e.Name, os, s})
	}
	good := c.Targets[:0]
	for _, t := range c.Targets {
		if t.score > -100 {
			good = append(good, t)
		}
	}
	c.Targets = good
	switch {
	case setup && (len(good) == 0 || best(setups) >= best(good)):
		c.Kind, c.Targets = "installer", setups
	case len(good) > 0:
		c.Kind = "portable"
	case disc:
		c.Kind = "disc"
	default:
		c.Kind = "unknown"
	}
	sort.SliceStable(c.Targets, func(i, j int) bool {
		a, b := c.Targets[i], c.Targets[j]
		if a.score == b.score && c.Kind == "installer" {
			return len(a.Path) < len(b.Path) // add-ons have the longer names
		}
		return a.score > b.score
	})
	seen := map[string]bool{}
	for _, t := range c.Targets {
		if !seen[t.OS] && t.score > 0 {
			seen[t.OS] = true
			c.Platforms = append(c.Platforms, t.OS)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(c.Platforms))) // windows, mac, linux
	if len(c.Targets) > 20 {
		c.Targets = c.Targets[:20]
	}
	return c
}

func best(t []Target) int {
	m := -1000
	for _, x := range t {
		m = max(m, x.score)
	}
	return m
}

// nameScore rewards an executable that is named after the game, in full or in part.
func nameScore(base, key string) int {
	b := titleKey(strings.TrimSuffix(base, path.Ext(base)))
	switch {
	case b == key:
		return 60
	case len(b) >= 3 && (strings.Contains(key, b) || strings.Contains(b, key)):
		return 35
	}
	return 0
}
