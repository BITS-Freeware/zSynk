package engine

import (
	"fmt"
	"path"

	"github.com/BITS-Freeware/zSynk/internal/blob"
	"github.com/BITS-Freeware/zSynk/internal/packages"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/safepath"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// MaxIndexEntries is how many paths a device reads in a peer's index,
// files and the deletes it remembers together. A library whose index
// holds more stops syncing.
const MaxIndexEntries = maxRemoteEntries

// Limits on what a peer's index may contain.
const (
	maxRemoteEntries = 1 << 20
	maxRemoteParts   = 1 << 16
	maxVectorLen     = 256
	maxDeviceIDLen   = 64
	// Counters stay exactly representable as JSON numbers everywhere and far
	// from overflow when this device increments them.
	maxCounter = 1 << 53
)

// checkRemote validates an index that came from a peer before anything uses
// it. Entries that fail are dropped and reported, not fatal: a dropped entry
// reads as "the peer didn't mention this path", which never deletes anything
// here.
func checkRemote(idx *reconcile.Index, folderID string) (*reconcile.Index, []string, error) {
	if idx == nil {
		return nil, nil, fmt.Errorf("engine: peer sent no index")
	}
	if idx.FolderID != folderID {
		return nil, nil, fmt.Errorf("engine: peer sent index for %q, want %q", idx.FolderID, folderID)
	}
	if len(idx.Entries) > maxRemoteEntries {
		return nil, nil, fmt.Errorf("engine: peer index has %d entries, limit %d", len(idx.Entries), maxRemoteEntries)
	}
	out := reconcile.NewIndex(idx.FolderID, idx.DeviceID)
	out.Folds = idx.Folds
	var dropped []string
	for key, e := range idx.Entries {
		if err := checkRemoteEntry(key, &e); err != nil {
			dropped = append(dropped, fmt.Sprintf("%q: %v", key, err))
			continue
		}
		out.Entries[key] = e
	}
	return out, dropped, nil
}

func checkRemoteEntry(key string, e *reconcile.Entry) error {
	if key != e.Path {
		return fmt.Errorf("key does not match path %q", e.Path)
	}
	if err := safepath.Check(e.Path); err != nil {
		return err
	}
	if e.Kind != reconcile.KindFile && e.Kind != reconcile.KindPackage && e.Kind != reconcile.KindDir {
		return fmt.Errorf("unsupported kind %q", e.Kind)
	}
	if err := checkVector(e.Vector); err != nil {
		return err
	}
	e.Ignored = false // what a peer ignores says nothing about this device
	if len(e.By) > maxDeviceIDLen {
		return fmt.Errorf("invalid device ID")
	}
	if e.Kind == reconcile.KindDir {
		return checkRemoteFolder(e)
	}
	if e.Kind == reconcile.KindPackage {
		e.Exec = false
	}
	if e.Deleted || e.Incomplete {
		// Reconcile never reads content fields from these.
		if blob.ValidateHash(e.Hash) != nil {
			e.Hash = ""
		}
		e.Size = max(e.Size, 0)
		e.Parts = nil
		return nil
	}
	if err := blob.ValidateHash(e.Hash); err != nil {
		return err
	}
	if e.Size < 0 {
		return fmt.Errorf("negative size")
	}
	if e.Kind == reconcile.KindFile {
		e.Parts = nil
		return nil
	}
	if len(e.Parts) > maxRemoteParts {
		return fmt.Errorf("%d parts, limit %d", len(e.Parts), maxRemoteParts)
	}
	for _, p := range e.Parts {
		if err := blob.ValidateHash(p); err != nil {
			return fmt.Errorf("part: %w", err)
		}
	}
	return nil
}

// checkRemoteFolder checks a folder entry: a path with no content, and
// not one this device would read as a package, which the scan here would
// record as one.
func checkRemoteFolder(e *reconcile.Entry) error {
	if e.Hash != "" || e.Size != 0 || len(e.Parts) > 0 || e.Exec {
		return fmt.Errorf("a folder has no content")
	}
	if packages.IsPackageName(path.Base(e.Path)) {
		return fmt.Errorf("a folder named as a package")
	}
	return nil
}

func checkVector(v vector.Vector) error {
	if len(v) > maxVectorLen {
		return fmt.Errorf("version vector has %d devices, limit %d", len(v), maxVectorLen)
	}
	for id, n := range v {
		if id == "" || len(id) > maxDeviceIDLen {
			return fmt.Errorf("version vector has an invalid device ID")
		}
		if n > maxCounter {
			return fmt.Errorf("version vector counter %d is too large", n)
		}
	}
	return nil
}
