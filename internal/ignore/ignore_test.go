package ignore

import (
	"io/fs"
	"strings"
	"testing"
	"time"
)

func TestMatch(t *testing.T) {
	m := Compile(append(GlobalPatterns(), ".obsidian/cache/", "*.tmp", "node_modules/", "logseq/bak/"))
	cases := []struct {
		path  string
		dir   bool
		match bool
	}{
		{"note.md", false, false},
		{".DS_Store", false, true},
		{"foo/bar.icloud", false, true},
		{".obsidian/cache/x", true, true},
		{".obsidian/cache", true, true},
		{".obsidian/cache", false, false},
		{".obsidian/workspace.json", false, false},
		{"scratch.tmp", false, true},
		{"plugins/node_modules/x", true, true},
		{"plugins/node_modules", true, true},
		{"plugins/node_modules", false, false},
		{"node_modules", false, false},
		{"logseq/bak/2026.md", false, true},
		{"Projects/logseq/bak/x.md", false, false},
		{".synk", true, true},
		{"notes/.synk", true, true},
		{"Keep.md", false, false},
	}
	for _, c := range cases {
		if got := m.Match(c.path, c.dir); got != c.match {
			t.Fatalf("%s dir=%v: got %v want %v", c.path, c.dir, got, c.match)
		}
	}
}

// Each pattern form on its own: where it's anchored, and whether it takes
// in what's inside a folder it matches.
func TestPatternForms(t *testing.T) {
	cases := []struct {
		patterns string // separated by spaces
		path     string
		dir      bool
		match    bool
	}{
		// A bare name matches at any depth, with everything in it.
		{"Old", "Old", false, true},
		{"Old", "a/Old/x.md", false, true},
		{"Old", "Older", false, false},
		{"*.tmp", "a/b.tmp", false, true},
		// A path floats, and one that starts with "/" is anchored.
		{"Work/Old", "Work/Old", true, true},
		{"Work/Old", "a/Work/Old", true, true},
		{"/Work/Old", "a/Work/Old", true, false},
		{"/Work", "Work", true, true},
		{"/Work", "a/Work", true, false},
		// A folder a path names takes in everything under it.
		{"Work/Old", "Work/Old/x.md", false, true},
		{"Work/Old", "Work/Old/a/b/x.md", false, true},
		{"Work/Old", "Work/Older/x.md", false, false},
		{"/Work", "Work/x.md", false, true},
		// A trailing "/" matches folders only.
		{"Work/Old/", "Work/Old", false, false},
		{"Work/Old/", "Work/Old", true, true},
		{"Work/Old/", "Work/Old/x.md", false, true},
		{"/Work/", "Work/x.md", false, true},
		// "**" stands for any number of folders, none included.
		{"Work/**", "Work/a/b.md", false, true},
		{"a/**/b.md", "a/b.md", false, true},
		{"a/**/b.md", "a/x/y/b.md", false, true},
		{"a/**/b.md", "a/x/y/c.md", false, false},
		{"**/cache/", "cache", true, true},
		{"**/cache/", "a/b/cache/x", false, true},
		{"**/cache/", "a/b/cache", false, false},
		{"a/**/b/", "a/x/y/b", true, true},
		// The last pattern that matches wins, except inside an ignored
		// folder, which is never looked into.
		{"*.md !keep.md", "keep.md", false, false},
		{"*.md !keep.md", "a/keep.md", false, false},
		{"!keep.md *.md", "keep.md", false, true},
		{"Work/ !Work/keep.md", "Work/keep.md", false, true},
		{"Work/** !Work/keep.md", "Work/keep.md", false, true},
		{"Work/ !Work/", "Work/keep.md", false, false},
		// Patterns that name nothing match nothing.
		{"/", "a.md", false, false},
		{"/", "a", true, false},
		{"//", "a/b.md", false, false},
		{"!", "a.md", false, false},
		{"#Work", "#Work", false, false},
		{"[", "[", false, false},
		// Paths are read the same with either separator.
		{`Work\Old`, "Work/Old", true, true},
		{"Work/Old", `Work\Old`, true, true},
		{"Work/Old", "./Work/Old", true, true},
	}
	for _, c := range cases {
		if got := Compile(strings.Fields(c.patterns)).Match(c.path, c.dir); got != c.match {
			t.Errorf("%q on %q (folder %v) = %v; want %v", c.patterns, c.path, c.dir, got, c.match)
		}
	}
}

// Many "**" in one pattern take no longer than a few: trying every way to
// split the path among them all but never finished on a deep one.
func TestManyDoubleStarsAreQuick(t *testing.T) {
	pattern := strings.Repeat("**/a/", 20) + "b"
	deep := strings.Repeat("a/", 60) + "c"
	done := make(chan bool, 1)
	go func() { done <- Compile([]string{pattern}).Match(deep, false) }()
	select {
	case got := <-done:
		if got {
			t.Fatalf("%q matched %q", pattern, deep)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still matching after 10 s")
	}
}

// Whatever the patterns, a path in an ignored folder is ignored: the scan
// doesn't look into the folder, so anything else reads as a delete.
func FuzzIgnoredFolderCoversItsFiles(f *testing.F) {
	for _, s := range [][3]string{
		{"Work/Old", "Work/Old", "x.md"},
		{"Work/\n!Work/x.md", "Work", "x.md"},
		{"a/**/b/\n!*.md", "a/b", "c/x.md"},
		{"/\n!/", "a", "b"},
		{"[\n*", "a", "b"},
	} {
		f.Add(s[0], s[1], s[2])
	}
	f.Fuzz(func(t *testing.T, patterns, folder, rest string) {
		if strings.Contains(folder+rest, `\`) {
			return // read as slashes, and no synced name has one
		}
		// No system takes a path over a few kilobytes.
		if len(patterns) > 200 || len(folder)+len(rest) > 1024 || !fs.ValidPath(folder) || !fs.ValidPath(rest) || folder == "." || rest == "." {
			return
		}
		m := Compile(strings.Split(patterns, "\n"))
		file := folder + "/" + rest
		if m.Match(folder, true) && !(m.Match(file, false) && m.Match(file, true)) {
			t.Fatalf("%q ignores the folder %q and not %q in it", patterns, folder, file)
		}
	})
}
