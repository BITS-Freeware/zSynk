package ignore

import (
	"path"
	"slices"
	"strings"
)

// Matcher is a small gitignore-style matcher (enough for app presets).
// Patterns are matched against slash-separated relative paths.
type Matcher struct {
	patterns []pat
}

type pat struct {
	dirOnly  bool
	neg      bool
	anchored bool // starts with "/", or is a path that ends with one
	segments []segment
}

// segment is one part of a pattern, between slashes.
type segment struct {
	text    string
	literal bool // no wildcards, so it matches only itself
}

func (s segment) match(name string) bool {
	if s.literal {
		return s.text == name
	}
	ok, err := path.Match(s.text, name)
	return err == nil && ok
}

func Compile(patterns []string) *Matcher {
	m := &Matcher{}
	for _, raw := range patterns {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		var p pat
		raw, p.neg = strings.CutPrefix(raw, "!")
		raw = strings.ReplaceAll(raw, "\\", "/")
		raw, p.dirOnly = strings.CutSuffix(raw, "/")
		raw, p.anchored = strings.CutPrefix(raw, "/")
		if raw == "" {
			continue // names nothing
		}
		for _, text := range strings.Split(raw, "/") {
			p.segments = append(p.segments, segment{text, !strings.ContainsAny(text, "*?[")})
		}
		if p.dirOnly && len(p.segments) > 1 {
			p.anchored = true
		}
		m.patterns = append(m.patterns, p)
	}
	return m
}

// Match reports whether rel is ignored: by the last pattern that matches
// it, or because a folder above it is. The scan never looks into an ignored
// folder, so a file in one has to be ignored too, whatever the patterns say
// about the file itself; otherwise it reads as deleted.
func (m *Matcher) Match(rel string, isDir bool) bool {
	rel = strings.ReplaceAll(rel, "\\", "/")
	rel = strings.TrimPrefix(rel, "./")
	parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
	for n := 1; n < len(parts); n++ {
		if m.match(parts[:n], true) {
			return true
		}
	}
	return m.match(parts, isDir)
}

// match reports what the last pattern that matches the path says, leaving
// out the folders above it.
func (m *Matcher) match(parts []string, isDir bool) bool {
	for _, p := range slices.Backward(m.patterns) {
		if p.match(parts, isDir) {
			return !p.neg
		}
	}
	return false
}

func (p pat) match(parts []string, isDir bool) bool {
	if p.dirOnly && !isDir {
		parts = parts[:len(parts)-1] // only the folders above it can match
	}
	if len(p.segments) == 1 && !p.anchored {
		// "*.tmp" and "node_modules/" match at any depth, with all that's
		// inside.
		return slices.ContainsFunc(parts, p.segments[0].match)
	}
	if p.dirOnly {
		// The folder itself, or anything inside it.
		for n := 1; n <= len(parts); n++ {
			if matchExact(p.segments, parts[:n]) {
				return true
			}
		}
		return false
	}
	if p.anchored {
		return matchExact(p.segments, parts)
	}
	for i := range parts {
		if matchExact(p.segments, parts[i:]) {
			return true
		}
	}
	return false
}

// matchExact reports whether pattern matches all of parts. "**" stands for
// any number of parts, none included. Only the last "**" seen ever needs to
// take in more, so the work is bounded by the two lengths multiplied.
func matchExact(pattern []segment, parts []string) bool {
	i, j := 0, 0
	star, from := -1, 0 // the last "**", and the first part after it
	for j < len(parts) {
		switch {
		case i < len(pattern) && pattern[i].text == "**":
			star, from = i, j
			i++
		case i < len(pattern) && pattern[i].match(parts[j]):
			i++
			j++
		case star >= 0:
			from++
			i, j = star+1, from
		default:
			return false
		}
	}
	for i < len(pattern) && pattern[i].text == "**" {
		i++
	}
	return i == len(pattern)
}

// GlobalPatterns are always excluded from libraries.
func GlobalPatterns() []string {
	return []string{
		".DS_Store",
		".AppleDouble",
		".LSOverride",
		"._*",
		".Spotlight-V100",
		".Trashes",
		".fseventsd",
		".TemporaryItems",
		"Thumbs.db",
		"*.icloud",
		".synk/",
		"*.synk-tmp-*",
	}
}
