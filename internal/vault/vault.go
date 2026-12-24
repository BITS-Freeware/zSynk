package vault

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BITS-Freeware/zSynk/internal/atomicfile"
	"github.com/BITS-Freeware/zSynk/internal/packages"
)

// Retention, unless the user sets otherwise (decision 0021).
const (
	KeepDefault     = 20
	MaxAgeDefault   = 30 * 24 * time.Hour
	MaxBytesDefault = 10 << 30

	keepDefault = KeepDefault
)

// ReasonMassDelete marks the copies a mass delete left. They are held:
// no limit removes them until the user releases them.
const ReasonMassDelete = "pre-mass-delete"

// heldMarker is the file in a version's directory that holds it.
const heldMarker = "held"

// tmpGrace is how long a snapshot may take before Prune counts what it's
// writing as left by a crash.
const tmpGrace = time.Hour

const stampFormat = "20060102T150405.000000000Z"

// Hidden names in the vault are work in progress: tmpPrefix for snapshots
// being written, gonePrefix for what Prune is removing.
const (
	tmpPrefix  = ".tmp-"
	gonePrefix = ".gone-"
)

// ErrNoVersion means the vault doesn't have the version asked for.
var ErrNoVersion = errors.New("vault: no such version")

type EntryMeta struct {
	FolderID string    `json:"folderId"`
	Path     string    `json:"path"`
	Hash     string    `json:"hash"`
	Kind     string    `json:"kind"`
	At       time.Time `json:"at"`
	Reason   string    `json:"reason"`
	Dir      string    `json:"dir"`
}

type Vault struct {
	Root string
	// Keep is how many versions of each path are kept. MaxAge is how long
	// versions and quarantined content are kept. MaxBytes bounds what they
	// all take: quarantined content goes first, then the oldest versions.
	// 0 is no limit. No limit removes a path's newest version, which is
	// the only copy of what was replaced or deleted, or a held version;
	// Usage says when those alone go over MaxBytes (decision 0021).
	Keep     int
	MaxAge   time.Duration
	MaxBytes int64

	// usage is what the last Prune found the vault holds.
	usage Usage

	// mu keeps Prune from removing a version that's being read, and from
	// removing a directory a snapshot is about to use.
	mu sync.Mutex

	// key is the at-rest key; nil for a plaintext vault. It comes from the
	// passphrase through Argon2id and never leaves the process.
	key []byte
}

// Version is a copy the vault keeps of a file or package, as it was before
// Synk replaced or deleted it.
type Version struct {
	// ID tells the path's versions apart.
	ID   string `json:"id"`
	Path string `json:"path"`
	// Kind is "file" or "package".
	Kind string    `json:"kind"`
	Hash string    `json:"hash"`
	At   time.Time `json:"at"`
	// Reason is "pre-overwrite" for content that was replaced,
	// "pre-delete" for content that was deleted, and ReasonMassDelete for
	// content a mass delete removed.
	Reason string `json:"reason"`
	// Size is how many bytes the copy holds.
	Size int64 `json:"size"`
	// Held is true until the user releases a mass delete's copy; no limit
	// removes it until then.
	Held bool `json:"held,omitempty"`
}

// Usage is what the vault holds, as of the last Prune.
type Usage struct {
	// Known is false until the vault has been pruned once.
	Known bool `json:"known"`
	// Bytes is what every kept version and quarantined item holds.
	Bytes int64 `json:"bytes"`
	// Held and HeldBytes count the copies held for the user.
	Held      int   `json:"held"`
	HeldBytes int64 `json:"heldBytes"`
	// MaxBytes is the size limit Prune worked to; 0 is no limit.
	MaxBytes int64 `json:"maxBytes"`
}

// Over reports whether the vault holds more than its size limit allows,
// which happens when the newest and held copies alone take more.
func (u Usage) Over() bool {
	return u.Known && u.MaxBytes > 0 && u.Bytes > u.MaxBytes
}

// Open opens the vault at root. A key of nil opens a plaintext vault; a
// vault that was encrypted needs the key its keycheck seals for, and
// refuses anything else with ErrVaultLocked.
func Open(root string, key []byte) (*Vault, error) {
	key, err := vaultKeyFor(root, key)
	if err != nil {
		return nil, err
	}
	v := &Vault{Root: root, Keep: KeepDefault, MaxAge: MaxAgeDefault, MaxBytes: MaxBytesDefault, key: key}
	if err := os.MkdirAll(filepath.Join(root, "versions"), 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(root, "quarantine"), 0o700); err != nil {
		return nil, err
	}
	return v, nil
}

// PathDir is where versions of one library path are kept. The path is hashed
// so deep or long library paths never become deep or long vault paths;
// meta.json in each version records the real path.
func (v *Vault) PathDir(folderID, rel string) string {
	sum := sha256.Sum256([]byte(rel))
	return filepath.Join(v.Root, "versions", folderID, hex.EncodeToString(sum[:16]))
}

// SnapshotFile keeps a copy of a file's current content, read from src.
func (v *Vault) SnapshotFile(folderID, rel string, src io.Reader, hash, reason string) (*EntryMeta, error) {
	return v.snapshot(folderID, rel, hash, packages.KindFile, reason, func(content string) error {
		return copyFile(src, content)
	})
}

// SnapshotTree keeps a copy of a package. src is rooted at the package;
// its regular files, folders, and links that stay inside it are copied,
// as the package's manifest records them.
func (v *Vault) SnapshotTree(folderID, rel string, src fs.FS, hash, reason string) (*EntryMeta, error) {
	return v.snapshot(folderID, rel, hash, packages.KindPackage, reason, func(content string) error {
		return copyTree(src, content)
	})
}

// snapshot builds the version in a temporary directory and renames it into
// place, so a version either exists completely or not at all.
func (v *Vault) snapshot(folderID, rel, hash string, kind packages.Kind, reason string, fill func(content string) error) (*EntryMeta, error) {
	parent := v.PathDir(folderID, rel)
	tmp, err := v.mkTemp(parent)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := fill(filepath.Join(tmp, "content")); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now().UTC()
	stamp, err := nextStamp(parent, now)
	if err != nil {
		return nil, err
	}
	final := filepath.Join(parent, stamp.Format(stampFormat))
	meta := &EntryMeta{FolderID: folderID, Path: rel, Hash: hash, Kind: string(kind), At: now, Reason: reason, Dir: final}
	if err := writeMeta(tmp, meta); err != nil {
		return nil, err
	}
	if err := v.sealDir(tmp); err != nil {
		return nil, err
	}
	if reason == ReasonMassDelete {
		if err := atomicfile.WriteFile(filepath.Join(tmp, heldMarker), nil, 0o600); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		return nil, err
	}
	syncDir(parent)
	v.prune(parent)
	return meta, nil
}

// nextStamp is the time that names a version of the path kept in parent,
// taken now. Names order a path's versions, and retention goes by that
// order, so it's after every version there: when the clock went back since
// one was kept, the new version would otherwise count as the oldest, and
// be the first one removed. Its metadata still says when it was taken.
func nextStamp(parent string, now time.Time) (time.Time, error) {
	names, err := versionNames(parent)
	if err != nil || len(names) == 0 {
		return now, err
	}
	if last, ok := stampOf(names[len(names)-1]); ok && !now.After(last) {
		return last.Add(time.Nanosecond), nil
	}
	return now, nil
}

// mkTemp makes a directory for a snapshot to fill in parent, making parent
// if needed.
func (v *Vault) mkTemp(parent string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, tmpPrefix)
}

// Versions lists the versions kept of rel in a library, newest first.
func (v *Vault) Versions(folderID, rel string) ([]Version, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	vs, err := versionsIn(v.PathDir(folderID, rel), v.key)
	if err != nil {
		return nil, err
	}
	// Two paths could hash to the same directory.
	vs = slices.DeleteFunc(vs, func(ver Version) bool { return ver.Path != rel })
	sortNewestFirst(vs)
	return vs, nil
}

// List lists the versions kept of every path in a library, newest first.
func (v *Vault) List(folderID string) ([]Version, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	dirs, err := subdirs(filepath.Join(v.Root, "versions", folderID))
	if err != nil {
		return nil, err
	}
	out := []Version{}
	for _, d := range dirs {
		vs, err := versionsIn(d, v.key)
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	sortNewestFirst(out)
	return out, nil
}

// Read calls read with version id of rel and where its content is: a file,
// or a directory for a package. The version stays until read returns. An
// encrypted vault hands the reader plaintext, and wipes it afterwards.
func (v *Vault) Read(folderID, rel, id string, read func(ver Version, content string) error) error {
	if !versionID(id) {
		return fmt.Errorf("%w: %q", ErrNoVersion, id)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	dir := filepath.Join(v.PathDir(folderID, rel), id)
	ver, err := readVersion(dir, v.key)
	if errors.Is(err, fs.ErrNotExist) || err == nil && ver.Path != rel {
		return fmt.Errorf("%w: %s of %s", ErrNoVersion, id, rel)
	}
	if err != nil {
		return err
	}
	content := filepath.Join(dir, "content")
	if v.key == nil {
		return read(ver, content)
	}
	plainRoot := filepath.Join(v.Root, "plain")
	if err := os.MkdirAll(plainRoot, 0o700); err != nil {
		return err
	}
	tmpd, err := os.MkdirTemp(plainRoot, "read-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpd)
	plainPath := filepath.Join(tmpd, "content")
	if err := decryptContent(v.key, content, plainPath); err != nil {
		return err
	}
	return read(ver, plainPath)
}

func readVersion(dir string, key []byte) (Version, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return Version{}, err
	}
	if key != nil && isSealed(raw) {
		if raw, err = openBytes(key, raw); err != nil {
			return Version{}, err
		}
	}
	var m EntryMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return Version{}, err
	}
	size, err := plainSizeOf(filepath.Join(dir, "content"))
	if err != nil {
		return Version{}, err
	}
	return Version{ID: filepath.Base(dir), Path: m.Path, Kind: m.Kind, Hash: m.Hash, At: m.At, Reason: m.Reason, Size: size, Held: isHeld(dir)}, nil
}

// isHeld reports whether the version in dir is held for the user.
func isHeld(dir string) bool {
	return exists(filepath.Join(dir, heldMarker))
}

// versionsIn reads the versions in a path's directory, leaving out any
// that can't be read.
func versionsIn(dir string, key []byte) ([]Version, error) {
	names, err := versionNames(dir)
	if err != nil {
		return nil, err
	}
	out := make([]Version, 0, len(names))
	for _, name := range names {
		if ver, err := readVersion(filepath.Join(dir, name), key); err == nil {
			out = append(out, ver)
		}
	}
	return out, nil
}

// versionNames lists the versions in a path's directory, oldest first.
func versionNames(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() && versionID(e.Name()) {
			names = append(names, e.Name())
		}
	}
	// ReadDir sorts by name, and names are times.
	return names, nil
}

func sortNewestFirst(vs []Version) {
	slices.SortFunc(vs, func(a, b Version) int {
		// IDs are times that keep a path's versions in the order they were
		// kept, whatever the clock said (nextStamp).
		return cmp.Or(strings.Compare(b.ID, a.ID), strings.Compare(a.Path, b.Path))
	})
}

// versionID reports whether name is a version's ID: the time it was kept,
// and a number if another version of the path was kept at the same time.
func versionID(name string) bool {
	stamp, n, numbered := strings.Cut(name, "-")
	if _, err := time.Parse(stampFormat, stamp); err != nil {
		return false
	}
	if !numbered {
		return true
	}
	_, err := strconv.ParseUint(n, 10, 32)
	return err == nil
}

// stampOf is the time in a version's or quarantined item's name.
func stampOf(name string) (time.Time, bool) {
	stamp, _, _ := strings.Cut(name, "-")
	t, err := time.Parse(stampFormat, stamp)
	return t, err == nil
}

// sizeOf is how many bytes the regular files at p hold, p being a file or
// a directory.
func sizeOf(p string) (int64, error) {
	var n int64
	err := filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		n += info.Size()
		return nil
	})
	return n, err
}

// Prune removes the versions and quarantined content that retention no
// longer keeps, and what interrupted snapshots left. It returns how many
// versions and quarantined items it removed, and how many bytes of content
// everything it removed held. Afterwards Usage says what the vault holds.
func (v *Vault) Prune(now time.Time) (removed int, freed int64, err error) {
	v.mu.Lock()
	doomed, usage, err := v.doomed(now)
	v.mu.Unlock()
	removed, freed, failed, rerr := v.remove(doomed)
	v.mu.Lock()
	usage.Bytes += failed
	v.usage = usage
	v.mu.Unlock()
	return removed, freed, errors.Join(err, rerr)
}

// SetLimits sets Keep, MaxAge, and MaxBytes; 0 is no limit.
func (v *Vault) SetLimits(keep int, maxAge time.Duration, maxBytes int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.Keep, v.MaxAge, v.MaxBytes = keep, maxAge, maxBytes
}

// Measure is what the vault would hold if Prune ran at now, without
// removing anything.
func (v *Vault) Measure(now time.Time) (Usage, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, usage, err := v.doomed(now)
	return usage, err
}

// Usage is what the vault held after the last Prune.
func (v *Vault) Usage() Usage {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.usage
}

// remove removes what Prune or Clear chose, and the folders that leaves
// empty. It returns how many versions and quarantined items it removed,
// the bytes of content everything it removed held, and the bytes of the
// versions and items it couldn't remove.
func (v *Vault) remove(doomed []victim) (removed int, freed, failed int64, err error) {
	v.mu.Lock()
	// Renaming is quick, so the lock isn't held while large trees are
	// removed.
	var gone []victim
	for _, d := range doomed {
		if name := filepath.Base(d.dir); !strings.HasPrefix(name, gonePrefix) {
			to := filepath.Join(filepath.Dir(d.dir), gonePrefix+name)
			if rerr := os.Rename(d.dir, to); rerr != nil {
				err = errors.Join(err, rerr)
				if d.item {
					failed += d.size
				}
				continue
			}
			d.dir = to
		}
		gone = append(gone, d)
	}
	v.mu.Unlock()
	for _, d := range gone {
		if rerr := os.RemoveAll(d.dir); rerr != nil {
			err = errors.Join(err, rerr)
			continue
		}
		freed += d.size
		if d.item {
			removed++
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	versions := filepath.Join(v.Root, "versions")
	for _, d := range gone {
		// Folders a path or a library no longer needs; Remove leaves any
		// that aren't empty.
		for p := filepath.Dir(d.dir); strings.HasPrefix(p, versions+string(filepath.Separator)); p = filepath.Dir(p) {
			if os.Remove(p) != nil {
				break
			}
		}
	}
	return removed, freed, failed, err
}

// victim is something Prune removes. item is false for what interrupted
// work left.
type victim struct {
	dir  string
	size int64
	item bool
}

// doomed lists what Prune removes, and what the vault holds once it has.
// A limit of 0 is no limit. No limit removes a path's newest version or a
// held one; they count towards the size limit all the same, so the vault
// can go over it, and Usage says so.
func (v *Vault) doomed(now time.Time) ([]victim, Usage, error) {
	keep, maxAge, maxBytes := v.Keep, v.MaxAge, v.MaxBytes
	usage := Usage{Known: true, MaxBytes: max(maxBytes, 0)}
	tooOld := func(at time.Time) bool { return maxAge > 0 && now.Sub(at) > maxAge }
	// What the count and age rules keep, the size rule may remove: first
	// quarantined content, then versions other than each path's newest,
	// oldest first.
	type kept struct {
		victim
		rank int
		at   time.Time
	}
	var out []victim
	var candidates []kept
	var errs []error
	leftover := func(dir string, info fs.FileInfo, tmp bool) {
		if tmp && now.Sub(info.ModTime()) <= tmpGrace {
			return
		}
		size, err := sizeOf(dir)
		errs = append(errs, err)
		out = append(out, victim{dir: dir, size: size})
	}
	libs, err := subdirs(filepath.Join(v.Root, "versions"))
	if err != nil {
		return nil, Usage{}, err
	}
	for _, lib := range libs {
		paths, err := subdirs(lib)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, p := range paths {
			ents, err := os.ReadDir(p)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			var versions []kept
			for _, e := range ents {
				dir := filepath.Join(p, e.Name())
				info, err := e.Info()
				switch {
				case err != nil:
					errs = append(errs, err)
				case strings.HasPrefix(e.Name(), gonePrefix):
					leftover(dir, info, false)
				case strings.HasPrefix(e.Name(), tmpPrefix):
					leftover(dir, info, true)
				case e.IsDir() && versionID(e.Name()):
					at, _ := stampOf(e.Name())
					size, err := plainSizeOf(filepath.Join(dir, "content"))
					errs = append(errs, err)
					if isHeld(dir) {
						usage.Held++
						usage.HeldBytes += size
						usage.Bytes += size
						continue
					}
					versions = append(versions, kept{victim{dir, size, true}, 1, at})
				}
			}
			for i, ver := range versions {
				switch {
				case i == len(versions)-1:
					// The newest version, which may be the only copy.
					usage.Bytes += ver.size
				case keep > 0 && i < len(versions)-keep, tooOld(ver.at):
					out = append(out, ver.victim)
				default:
					candidates = append(candidates, ver)
				}
			}
		}
	}
	quarantine := filepath.Join(v.Root, "quarantine")
	ents, err := os.ReadDir(quarantine)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, e := range ents {
		dir := filepath.Join(quarantine, e.Name())
		info, err := e.Info()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if strings.HasPrefix(e.Name(), gonePrefix) {
			leftover(dir, info, false)
			continue
		}
		at, ok := stampOf(e.Name())
		if !ok {
			at = info.ModTime()
		}
		size, err := plainSizeOf(dir)
		errs = append(errs, err)
		if tooOld(at) {
			out = append(out, victim{dir, size, true})
		} else {
			candidates = append(candidates, kept{victim{dir, size, true}, 0, at})
		}
	}

	// Plaintext handed to readers never outlives the read, but a crash
	// mid-read leaves a temp behind; sweep it like other leftovers.
	plainRoot := filepath.Join(v.Root, "plain")
	if ents, err := os.ReadDir(plainRoot); err == nil {
		for _, e := range ents {
			dir := filepath.Join(plainRoot, e.Name())
			info, err := e.Info()
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if now.Sub(info.ModTime()) > tmpGrace {
				size, err := sizeOf(dir)
				errs = append(errs, err)
				out = append(out, victim{dir, size, false})
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}

	for _, c := range candidates {
		usage.Bytes += c.size
	}
	slices.SortStableFunc(candidates, func(a, b kept) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), a.at.Compare(b.at))
	})
	for _, c := range candidates {
		if maxBytes <= 0 || usage.Bytes <= maxBytes {
			break
		}
		out = append(out, c.victim)
		usage.Bytes -= c.size
	}
	return out, usage, errors.Join(errs...)
}

// Release lets retention apply again to the copies held in library
// folderID, or in every library if folderID is empty. It returns how many
// it released. The next Prune removes those the limits don't keep.
func (v *Vault) Release(folderID string) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	libs, err := v.libraryDirs(folderID)
	if err != nil {
		return 0, err
	}
	released := 0
	var errs []error
	for _, lib := range libs {
		paths, err := subdirs(lib)
		errs = append(errs, err)
		for _, p := range paths {
			names, err := versionNames(p)
			errs = append(errs, err)
			for _, name := range names {
				err := os.Remove(filepath.Join(p, name, heldMarker))
				switch {
				case err == nil:
					released++
				case !errors.Is(err, fs.ErrNotExist):
					errs = append(errs, err)
				}
			}
		}
	}
	return released, errors.Join(errs...)
}

// Clear removes every version kept in library folderID before cutoff,
// each path's newest included, except held ones. An empty folderID clears
// every library, and quarantined content from before cutoff as well. It
// returns how many versions and quarantined items it removed, and how many
// bytes they held.
func (v *Vault) Clear(folderID string, cutoff time.Time) (removed int, freed int64, err error) {
	v.mu.Lock()
	libs, err := v.libraryDirs(folderID)
	var doomed []victim
	var errs []error
	before := func(name string) bool {
		at, ok := stampOf(name)
		return ok && at.Before(cutoff)
	}
	for _, lib := range libs {
		paths, err := subdirs(lib)
		errs = append(errs, err)
		for _, p := range paths {
			names, err := versionNames(p)
			errs = append(errs, err)
			for _, name := range names {
				dir := filepath.Join(p, name)
				if !before(name) || isHeld(dir) {
					continue
				}
				size, err := plainSizeOf(filepath.Join(dir, "content"))
				errs = append(errs, err)
				doomed = append(doomed, victim{dir, size, true})
			}
		}
	}
	if folderID == "" {
		quarantine := filepath.Join(v.Root, "quarantine")
		ents, qerr := os.ReadDir(quarantine)
		if qerr != nil && !errors.Is(qerr, fs.ErrNotExist) {
			errs = append(errs, qerr)
		}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".") || !before(e.Name()) {
				continue
			}
			dir := filepath.Join(quarantine, e.Name())
			size, err := plainSizeOf(dir)
			errs = append(errs, err)
			doomed = append(doomed, victim{dir, size, true})
		}
	}
	v.mu.Unlock()
	removed, freed, _, rerr := v.remove(doomed)
	return removed, freed, errors.Join(err, errors.Join(errs...), rerr)
}

// libraryDirs lists the versions folders of library folderID, or of every
// library if folderID is empty.
func (v *Vault) libraryDirs(folderID string) ([]string, error) {
	versions := filepath.Join(v.Root, "versions")
	if folderID == "" {
		return subdirs(versions)
	}
	if folderID != filepath.Base(folderID) || strings.HasPrefix(folderID, ".") {
		return nil, fmt.Errorf("vault: invalid library %q", folderID)
	}
	dir := filepath.Join(versions, folderID)
	if !exists(dir) {
		return nil, nil
	}
	return []string{dir}, nil
}

// subdirs lists the directories in dir that aren't work in progress.
func subdirs(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}

// Quarantine keeps bytes that failed verification. name is only a label and
// often comes from a peer, so it is reduced to a safe single path component.
func (v *Vault) Quarantine(name string, data []byte, note string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	stamp := time.Now().UTC().Format(stampFormat)
	parent := filepath.Join(v.Root, "quarantine")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	label := quarantineLabel(name)
	if v.key != nil {
		// The name may name user content; don't put it on disk.
		label = "quarantined"
	}
	dir, err := os.MkdirTemp(parent, stamp+"-"+label+"-")
	if err != nil {
		return "", err
	}
	if err := v.writeSecret(filepath.Join(dir, "payload"), data); err != nil {
		return "", err
	}
	if err := v.writeSecret(filepath.Join(dir, "note.txt"), []byte(note)); err != nil {
		return "", err
	}
	return dir, nil
}

// writeSecret writes bytes into the vault, sealed when the vault is.
func (v *Vault) writeSecret(path string, data []byte) error {
	if v.key != nil {
		data, _ = sealBytes(v.key, data)
	}
	return atomicfile.WriteFile(path, data, 0o600)
}

func quarantineLabel(name string) string {
	const max = 64
	var b strings.Builder
	for _, r := range name {
		if b.Len() == max {
			break
		}
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unnamed"
	}
	return b.String()
}

func writeMeta(dir string, meta *EntryMeta) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(dir, "meta.json"), b, 0o600)
}

// prune enforces the count limit on one path's versions after a snapshot,
// leaving held versions alone.
func (v *Vault) prune(dir string) {
	if v.Keep <= 0 {
		return
	}
	names, err := versionNames(dir)
	if err != nil {
		return
	}
	names = slices.DeleteFunc(names, func(name string) bool { return isHeld(filepath.Join(dir, name)) })
	for i := 0; i < len(names)-v.Keep; i++ {
		_ = os.RemoveAll(filepath.Join(dir, names[i]))
	}
}

func copyFile(src io.Reader, dest string) error {
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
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

func copyTree(src fs.FS, dest string) error {
	return fs.WalkDir(src, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out := filepath.Join(dest, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(out, 0o700)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return copyLink(src, rel, out)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := src.Open(rel)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		return copyFile(f, out)
	})
}

// copyLink copies the link at rel in src to dest. A link that could lead
// outside its package is left out; its package isn't one zSynk syncs.
func copyLink(src fs.FS, rel, dest string) error {
	target, err := fs.ReadLink(src, rel)
	if err != nil {
		return err
	}
	if packages.CheckLinkTarget(target) != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	return os.Symlink(target, dest)
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func syncDir(dir string) {
	f, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}
