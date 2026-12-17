package packages

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/blob"
	"github.com/BITS-Freeware/zSynk/internal/ignore"
)

func TestPackageManifestStable(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "Talk.key")
	if err := os.MkdirAll(filepath.Join(pkg, "Data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "Index.zip"), []byte("index"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "Data", "img.png"), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, raw1, err := BuildManifest(pkg, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, raw2, err := BuildManifest(pkg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if HashManifest(raw1) != HashManifest(raw2) {
		t.Fatal("unstable hash")
	}
	if !IsPackageName("Talk.key") || IsPackageName("Talk.md") {
		t.Fatal("ext detect")
	}
}

func TestMaterialize(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "Essay.textbundle")
	if err := os.MkdirAll(filepath.Join(pkg, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "text.md"), []byte("# hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "info.json"), []byte(`{"type":"note"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	man, _, err := BuildManifest(pkg, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := blob.New(filepath.Join(dir, "blobs"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range man.Files {
		data, err := os.ReadFile(filepath.Join(pkg, filepath.FromSlash(f.RelPath)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Put(data); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "out.textbundle")
	if err := Materialize(openEmptyRoot(t, out), man, store.Open); err != nil {
		t.Fatal(err)
	}
	got, _, err := BuildManifest(out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if HashManifest(mustCanon(t, man)) != HashManifest(mustCanon(t, got)) {
		t.Fatal("round trip mismatch")
	}
}

func TestMaterializeRejectsUnsafeManifests(t *testing.T) {
	dir := t.TempDir()
	store, err := blob.New(filepath.Join(dir, "blobs"), nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("planted")
	h, err := store.Put(payload)
	if err != nil {
		t.Fatal(err)
	}
	part := func(rel string) FilePart { return FilePart{RelPath: rel, Hash: h, Size: int64(len(payload))} }
	cases := map[string]*Manifest{
		"parent":     {Kind: KindPackage, Files: []FilePart{part("../planted")}},
		"absolute":   {Kind: KindPackage, Files: []FilePart{part(filepath.Join(dir, "planted"))}},
		"synk":       {Kind: KindPackage, Files: []FilePart{part(".synk/planted")}},
		"duplicate":  {Kind: KindPackage, Files: []FilePart{part("a"), part("a")}},
		"unsorted":   {Kind: KindPackage, Files: []FilePart{part("b"), part("a")}},
		"bad hash":   {Kind: KindPackage, Files: []FilePart{{RelPath: "a", Hash: "../../x", Size: 1}}},
		"wrong kind": {Kind: KindFile, Files: []FilePart{part("a")}},
		"link out":   {Kind: KindPackage, Links: []Link{{RelPath: "a", Target: "../planted"}}},
		"link home":  {Kind: KindPackage, Links: []Link{{RelPath: "a", Target: dir}}},
		"link to .":  {Kind: KindPackage, Links: []Link{{RelPath: "a", Target: "."}}},
		"through a link": {Kind: KindPackage, Files: []FilePart{part("cur/planted")},
			Links: []Link{{RelPath: "cur", Target: "Data"}}},
		"inside an empty folder": {Kind: KindPackage, Files: []FilePart{part("d/x")}, Dirs: []string{"d"}},
		"file and link":          {Kind: KindPackage, Files: []FilePart{part("a")}, Links: []Link{{RelPath: "a", Target: "b"}}},
		"file and folder":        {Kind: KindPackage, Files: []FilePart{part("a")}, Dirs: []string{"a"}},
		"unsorted folders":       {Kind: KindPackage, Dirs: []string{"b", "a"}},
		"unsorted links":         {Kind: KindPackage, Links: []Link{{RelPath: "b", Target: "x"}, {RelPath: "a", Target: "x"}}},
		"folder out":             {Kind: KindPackage, Dirs: []string{"../planted"}},
	}
	for name, m := range cases {
		out := filepath.Join(dir, "pkgs", name, "out.textbundle")
		if err := Materialize(openEmptyRoot(t, out), m, store.Open); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, p := range []string{filepath.Join(dir, "planted"), filepath.Join(dir, "pkgs", "planted")} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("a manifest part was written outside the package at %s", p)
		}
	}
}

func TestMaterializeRejectsWrongSize(t *testing.T) {
	dir := t.TempDir()
	store, err := blob.New(filepath.Join(dir, "blobs"), nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := store.Put([]byte("four"))
	if err != nil {
		t.Fatal(err)
	}
	m := &Manifest{Kind: KindPackage, Files: []FilePart{{RelPath: "a", Hash: h, Size: 3}}}
	if err := Materialize(openEmptyRoot(t, filepath.Join(dir, "out")), m, store.Open); err == nil {
		t.Fatal("a part whose size disagrees with its blob was accepted")
	}
}

// A link that leads out of a package is never followed. It used to be
// dropped, which tore the package; now the package isn't captured, and
// the scan reports why.
func TestBuildManifestRefusesLinksOutOfThePackage(t *testing.T) {
	for _, target := range []string{"/etc/passwd", "../outside", "Data/../../outside", "./Data", "Data//img.png"} {
		pkg := filepath.Join(t.TempDir(), "Doc.pages")
		if err := os.MkdirAll(pkg, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkg, "Index.zip"), []byte("i"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(pkg, "link")); err != nil {
			t.Fatal(err)
		}
		if m, _, err := BuildManifest(pkg, nil); !errors.Is(err, ErrLinkTarget) {
			t.Errorf("a link to %q: manifest %+v, %v; want ErrLinkTarget", target, m, err)
		}
	}
}

func openEmptyRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func mustCanon(t *testing.T, m *Manifest) []byte {
	t.Helper()
	b, err := Canonical(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A package keeps its empty folders and its links: the manifest lists
// them, materializing makes them, and the copy's manifest is the same.
// A folder holding only what's ignored counts as empty.
func TestManifestKeepsEmptyFoldersAndLinks(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "Novel.scriv")
	write := func(rel, data string) {
		p := filepath.Join(pkg, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Files/Data/chapter.rtf", "chapter")
	write("Settings/.DS_Store", "finder")
	for _, d := range []string{"Snapshots", "Files/Trash/Empty"} {
		if err := os.MkdirAll(filepath.Join(pkg, filepath.FromSlash(d)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for rel, target := range map[string]string{"Current": "Files/Data", "Files/Latest": "Data/chapter.rtf"} {
		if err := os.Symlink(target, filepath.Join(pkg, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	ig := ignore.Compile(ignore.GlobalPatterns())
	man, raw, err := BuildManifest(pkg, ig)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Files/Trash/Empty", "Settings", "Snapshots"}; !slices.Equal(man.Dirs, want) {
		t.Errorf("empty folders %v; want %v", man.Dirs, want)
	}
	if want := []Link{{"Current", "Files/Data"}, {"Files/Latest", "Data/chapter.rtf"}}; !slices.Equal(man.Links, want) {
		t.Errorf("links %v; want %v", man.Links, want)
	}

	store, err := blob.New(filepath.Join(dir, "blobs"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put([]byte("chapter")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.scriv")
	if err := Materialize(openEmptyRoot(t, out), man, store.Open); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(out, "Current")); err != nil || target != "Files/Data" {
		t.Errorf("Current links to %q (%v)", target, err)
	}
	if st, err := os.Lstat(filepath.Join(out, "Snapshots")); err != nil || !st.IsDir() {
		t.Errorf("Snapshots isn't a folder: %v", err)
	}
	_, again, err := BuildManifest(out, ig)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(raw) {
		t.Errorf("the copy's manifest differs:\n%s\n%s", again, raw)
	}
}

// A package with no empty folders or links has the manifest it had
// before those were recorded, so its hash, and its place in every index,
// stays the same.
func TestAManifestWithoutFoldersOrLinksIsUnchanged(t *testing.T) {
	pkg := filepath.Join(t.TempDir(), "Talk.key")
	if err := os.MkdirAll(filepath.Join(pkg, "Data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "Data", "a"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, raw, err := BuildManifest(pkg, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"package","files":[{"path":"Data/a","hash":"ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb","size":1}]}`
	if string(raw) != want {
		t.Fatalf("manifest %s; want %s", raw, want)
	}
}
