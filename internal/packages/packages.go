package packages

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
	"github.com/BITS-Freeware/zSynk/internal/blob"
	"github.com/BITS-Freeware/zSynk/internal/ignore"
	"github.com/BITS-Freeware/zSynk/internal/safepath"
)

// Document packages that must be copied as a single unit. Syncing their
// interior files independently is a well-known way to corrupt iWork and
// textbundle documents.
var DefaultExtensions = []string{
	".pages",
	".key",
	".numbers",
	".textbundle",
	".rtfd",
	".ulysses",
	".ulgroup",
	".scriv",
	".band",
}

type Kind string

const (
	KindFile    Kind = "file"
	KindPackage Kind = "package"
	KindDir     Kind = "dir"
)

type FilePart struct {
	RelPath string `json:"path"`
	Hash    string `json:"hash"`
	Size    int64  `json:"size"`
}

// Link is a symbolic link inside a package, kept as its target.
type Link struct {
	RelPath string `json:"path"`
	Target  string `json:"target"`
}

// Manifest lists what a package holds. Dirs are its empty folders: a
// folder holding anything else in the manifest comes with it. Both Dirs
// and Links are left out when there are none, so a package without them
// hashes as it did before they were recorded.
type Manifest struct {
	Kind  Kind       `json:"kind"`
	Files []FilePart `json:"files"`
	Dirs  []string   `json:"dirs,omitempty"`
	Links []Link     `json:"links,omitempty"`
}

// ErrLinkTarget means a link in a package names a target that could lead
// outside it.
var ErrLinkTarget = errors.New("packages: a link's target could lead outside its package")

// CheckLinkTarget accepts a link target only if it is relative and names
// no "." or ".." step. Such a link, and any link it leads through, stays
// in the folder that holds it, so none can reach outside the package.
func CheckLinkTarget(target string) error {
	if target == "" || len(target) > maxLinkTarget || strings.ContainsRune(target, 0) || strings.HasPrefix(target, "/") {
		return ErrLinkTarget
	}
	for _, step := range strings.Split(target, "/") {
		if step == "" || step == "." || step == ".." {
			return ErrLinkTarget
		}
	}
	return nil
}

// maxLinkTarget is the longest target macOS allows.
const maxLinkTarget = 1024

func IsPackageName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	for _, e := range DefaultExtensions {
		if ext == e {
			return true
		}
	}
	return false
}

// HashFile hashes a regular file without reading it all into memory.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	return atomicfile.HashReader(f)
}

// BuildManifest walks a package directory and returns a canonical manifest.
func BuildManifest(root string, ig *ignore.Matcher) (*Manifest, []byte, error) {
	return BuildManifestFS(os.DirFS(root), ig)
}

// BuildManifestFS is BuildManifest over fsys, which is rooted at the package.
// Regular files are parts, and empty folders and symbolic links are kept;
// special files are skipped. A name a peer would refuse, or a link that
// could lead outside the package, fails the whole manifest, because a
// package synced without one of its files is a torn package.
func BuildManifestFS(fsys fs.FS, ig *ignore.Matcher) (*Manifest, []byte, error) {
	var files []FilePart
	var links []Link
	// folders are every folder walked; holding are those with something
	// the manifest records in them.
	folders, holding := map[string]bool{}, map[string]bool{}
	hold := func(rel string) {
		for d := path.Dir(rel); d != "." && !holding[d]; d = path.Dir(d) {
			holding[d] = true
		}
	}
	err := fs.WalkDir(fsys, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if ig != nil && ig.Match(rel, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		isLink := d.Type()&fs.ModeSymlink != 0
		if !d.IsDir() && !isLink && !d.Type().IsRegular() {
			return nil
		}
		if err := safepath.Check(rel); err != nil {
			return fmt.Errorf("packages: part %q: %w", rel, err)
		}
		hold(rel)
		switch {
		case d.IsDir():
			folders[rel] = true
		case isLink:
			target, err := fs.ReadLink(fsys, rel)
			if err != nil {
				return err
			}
			if err := CheckLinkTarget(target); err != nil {
				return fmt.Errorf("%w: %q links to %q", err, rel, target)
			}
			links = append(links, Link{RelPath: rel, Target: target})
		default:
			f, err := fsys.Open(rel)
			if err != nil {
				return err
			}
			h, n, err := atomicfile.HashReader(f)
			_ = f.Close()
			if err != nil {
				return err
			}
			files = append(files, FilePart{RelPath: rel, Hash: h, Size: n})
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	var empty []string
	for d := range folders {
		if !holding[d] {
			empty = append(empty, d)
		}
	}
	sort.Strings(empty)
	sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })
	sort.Slice(links, func(i, j int) bool { return links[i].RelPath < links[j].RelPath })
	m := &Manifest{Kind: KindPackage, Files: files, Dirs: empty, Links: links}
	raw, err := Canonical(m)
	if err != nil {
		return nil, nil, err
	}
	return m, raw, nil
}

func Canonical(m *Manifest) ([]byte, error) {
	return json.Marshal(m)
}

func HashManifest(raw []byte) string {
	return atomicfile.HashBytes(raw)
}

// ParseManifest decodes and validates manifest bytes, which may have come
// from a peer.
func ParseManifest(raw []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("packages: manifest: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Validate checks that every part is a safe relative path with a valid hash
// and that parts are listed once each, in the sorted order BuildManifest uses.
// Empty folders and links are checked the same way; nothing may be inside
// a file, a link, or a folder the manifest says is empty; and every link's
// target must stay in the package.
func (m *Manifest) Validate() error {
	if m.Kind != KindPackage {
		return fmt.Errorf("packages: manifest kind is %q", m.Kind)
	}
	what := make(map[string]string, len(m.Files)+len(m.Dirs)+len(m.Links))
	add := func(rel, kind, prev string) error {
		if err := safepath.Check(rel); err != nil {
			return fmt.Errorf("packages: %s %q: %w", kind, rel, err)
		}
		if prev != "" && prev >= rel {
			return fmt.Errorf("packages: %ss are not sorted and unique at %q", kind, rel)
		}
		if other, ok := what[rel]; ok {
			return fmt.Errorf("packages: %q is both a %s and a %s", rel, other, kind)
		}
		what[rel] = kind
		return nil
	}
	for i, f := range m.Files {
		prev := ""
		if i > 0 {
			prev = m.Files[i-1].RelPath
		}
		if err := add(f.RelPath, "part", prev); err != nil {
			return err
		}
		if err := blob.ValidateHash(f.Hash); err != nil {
			return fmt.Errorf("packages: part %q: %w", f.RelPath, err)
		}
		if f.Size < 0 {
			return fmt.Errorf("packages: part %q has a negative size", f.RelPath)
		}
	}
	for i, d := range m.Dirs {
		prev := ""
		if i > 0 {
			prev = m.Dirs[i-1]
		}
		if err := add(d, "folder", prev); err != nil {
			return err
		}
	}
	for i, l := range m.Links {
		prev := ""
		if i > 0 {
			prev = m.Links[i-1].RelPath
		}
		if err := add(l.RelPath, "link", prev); err != nil {
			return err
		}
		if err := CheckLinkTarget(l.Target); err != nil {
			return fmt.Errorf("%w: %q links to %q", err, l.RelPath, l.Target)
		}
	}
	for rel := range what {
		for d := path.Dir(rel); d != "."; d = path.Dir(d) {
			if kind, ok := what[d]; ok {
				return fmt.Errorf("packages: %q is inside the %s %q", rel, kind, d)
			}
		}
	}
	return nil
}

// BlobOpen streams the content for hash. The reader must fail before EOF
// if the content doesn't match; blob.Store.Open does.
type BlobOpen func(hash string) (io.ReadCloser, int64, error)

// Materialize writes the package described by m into dir, which must be
// empty. dir confines every write, so a part can't land outside it.
func Materialize(dir *os.Root, m *Manifest, open BlobOpen) error {
	if err := m.Validate(); err != nil {
		return err
	}
	dirs := map[string]bool{".": true}
	for _, f := range m.Files {
		if d := path.Dir(f.RelPath); d != "." {
			if err := dir.MkdirAll(d, 0o700); err != nil {
				return err
			}
			for ; d != "."; d = path.Dir(d) {
				dirs[d] = true
			}
		}
		if err := writePart(dir, f, open); err != nil {
			return fmt.Errorf("packages: part %q: %w", f.RelPath, err)
		}
	}
	for _, d := range m.Dirs {
		if err := dir.MkdirAll(d, 0o700); err != nil {
			return err
		}
		for ; d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	// Links go last. Validate saw that nothing is inside one, so no write
	// above went through a link.
	for _, l := range m.Links {
		d := path.Dir(l.RelPath)
		if d != "." {
			if err := dir.MkdirAll(d, 0o700); err != nil {
				return err
			}
		}
		if err := dir.Symlink(l.Target, l.RelPath); err != nil {
			return fmt.Errorf("packages: link %q: %w", l.RelPath, err)
		}
		for ; d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	for d := range dirs {
		if err := SyncDir(dir, d); err != nil {
			return err
		}
	}
	return nil
}

func writePart(dir *os.Root, f FilePart, open BlobOpen) error {
	src, size, err := open(f.Hash)
	if err != nil {
		return err
	}
	defer src.Close()
	if size != f.Size {
		// Reading it all tells damaged content, which the store then
		// drops, from a manifest that's wrong.
		if _, err := io.Copy(io.Discard, src); err != nil {
			return err
		}
		return ErrManifestMismatch
	}
	out, err := dir.OpenFile(f.RelPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// SyncDir fsyncs a directory inside root so new entries in it are durable.
func SyncDir(root *os.Root, name string) error {
	d, err := root.Open(name)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

var ErrManifestMismatch = errors.New("packages: content does not match manifest")
