package reconcile

import (
	"path"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/BITS-Freeware/zSynk/internal/vector"
)

func idx(id string, entries ...Entry) *Index {
	i := NewIndex("lib", id)
	for _, e := range entries {
		if e.Vector == nil {
			e.Vector = vector.Vector{}
		}
		i.Entries[e.Path] = e
	}
	return i
}

func TestRemoteCreate(t *testing.T) {
	local := idx("A")
	remote := idx("B", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"B": 1}})
	ops := Reconcile(local, remote)
	if len(ops) != 1 || ops[0].Kind != OpSet || ops[0].Hash != "h1" {
		t.Fatalf("%+v", ops)
	}
}

func TestLocalOnlyNotDeleted(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1}})
	remote := idx("B")
	ops := Reconcile(local, remote)
	if len(ops) != 0 {
		t.Fatalf("must not delete unseen files: %+v", ops)
	}
}

func TestRemoteDominates(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1}})
	remote := idx("B", Entry{Path: "a.md", Kind: KindFile, Hash: "h2", Vector: vector.Vector{"A": 1, "B": 1}})
	ops := Reconcile(local, remote)
	if len(ops) != 1 || ops[0].Kind != OpSet || ops[0].Hash != "h2" {
		t.Fatalf("%+v", ops)
	}
}

func TestLocalDominates(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Kind: KindFile, Hash: "h2", Vector: vector.Vector{"A": 2, "B": 1}})
	remote := idx("B", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1, "B": 1}})
	ops := Reconcile(local, remote)
	if len(ops) != 0 {
		t.Fatalf("%+v", ops)
	}
}

func TestConcurrentConflictDeterministic(t *testing.T) {
	h1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	h2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	local := idx("A", Entry{Path: "Essay.md", Kind: KindFile, Hash: h1, Vector: vector.Vector{"A": 2, "B": 1}})
	remote := idx("B", Entry{Path: "Essay.md", Kind: KindFile, Hash: h2, Vector: vector.Vector{"A": 1, "B": 2}})
	opsA := Reconcile(local, remote)
	opsB := Reconcile(remote, local)
	if len(opsA) != 1 || opsA[0].Kind != OpConflict {
		t.Fatalf("A: %+v", opsA)
	}
	if len(opsB) != 1 || opsB[0].Kind != OpConflict {
		t.Fatalf("B: %+v", opsB)
	}
	if opsA[0].Hash != opsB[0].Hash {
		t.Fatalf("winner mismatch %s vs %s", opsA[0].Hash, opsB[0].Hash)
	}
	if opsA[0].Hash != h1 { // h1 < h2 so h1 wins original path
		t.Fatalf("expected lexicographic winner h1, got %s", opsA[0].Hash)
	}
	if opsA[0].ConflictHash != h2 || opsB[0].ConflictHash != h2 {
		t.Fatalf("loser should be h2: A=%s B=%s", opsA[0].ConflictHash, opsB[0].ConflictHash)
	}
	if opsA[0].ConflictPath != opsB[0].ConflictPath {
		t.Fatal("conflict path must match")
	}
	if !IsConflictName(opsA[0].ConflictPath) {
		t.Fatal(opsA[0].ConflictPath)
	}
}

func TestConflictKeepsTheLaterEditAtThePath(t *testing.T) {
	// The older edit has the smaller hash, which used to decide.
	older := Entry{Path: "Essay.md", Kind: KindFile, Hash: "aaaa1111", Size: 1, Vector: vector.Vector{"A": 2, "B": 1}, Meta: Meta{MTime: 100, By: "A"}}
	newer := Entry{Path: "Essay.md", Kind: KindFile, Hash: "bbbb2222", Size: 2, Vector: vector.Vector{"A": 1, "B": 2}, Meta: Meta{Exec: true, MTime: 200, By: "B"}}
	for _, c := range []struct {
		at            string
		local, remote Entry
	}{{"A", older, newer}, {"B", newer, older}} {
		ops := Reconcile(idx(c.at, c.local), idx("other", c.remote))
		if len(ops) != 1 || ops[0].Kind != OpConflict {
			t.Fatalf("at %s: %+v", c.at, ops)
		}
		op := ops[0]
		if op.Hash != newer.Hash || op.Size != newer.Size || op.Meta != newer.Meta {
			t.Errorf("at %s, the later edit isn't at the path: %+v", c.at, op)
		}
		if op.ConflictHash != older.Hash || op.ConflictSize != older.Size || op.ConflictMeta != older.Meta || op.ConflictPath != ConflictPath("Essay.md", older.Hash) {
			t.Errorf("at %s, the conflict copy isn't the older edit: %+v", c.at, op)
		}
		if !vector.Equal(op.Vector, vector.Vector{"A": 2, "B": 2}) {
			t.Errorf("at %s: vector %v", c.at, op.Vector)
		}
	}
}

func TestWinsIsATotalOrder(t *testing.T) {
	base := Entry{Kind: KindFile, Hash: "bbbb", Meta: Meta{MTime: 100, By: "B"}}
	with := func(change func(*Entry)) Entry {
		e := base
		change(&e)
		return e
	}
	// Each winner loses on every rule after the one that decides.
	for _, c := range []struct {
		name          string
		winner, loser Entry
	}{
		{"a folder over a file", Entry{Kind: KindDir}, with(func(e *Entry) { e.MTime, e.By, e.Hash = 101, "C", "aaaa" })},
		{"a folder over a package", Entry{Kind: KindDir}, with(func(e *Entry) { e.MTime, e.Kind = 101, KindPackage })},
		{"the later edit", with(func(e *Entry) { e.MTime, e.By, e.Hash, e.Kind = 101, "A", "cccc", KindPackage }), base},
		{"the device that sorts last", with(func(e *Entry) { e.By, e.Hash, e.Kind = "C", "cccc", KindPackage }), base},
		{"the smaller hash", with(func(e *Entry) { e.Hash, e.Kind = "aaaa", KindPackage }), base},
		{"a file over a package", base, with(func(e *Entry) { e.Kind, e.Exec = KindPackage, true })},
		{"the executable one", with(func(e *Entry) { e.Exec = true }), base},
	} {
		if !wins(c.winner, c.loser) || wins(c.loser, c.winner) {
			t.Errorf("%s: wins(winner, loser) = %v, wins(loser, winner) = %v", c.name, wins(c.winner, c.loser), wins(c.loser, c.winner))
		}
	}
	exec := with(func(e *Entry) { e.Exec = true })
	if wins(base, base) || wins(exec, exec) {
		t.Error("a version wins over itself")
	}
}

func TestOnlyTheExecutableBitChanged(t *testing.T) {
	plain := Entry{Path: "run.sh", Kind: KindFile, Hash: "h1", Size: 3, Vector: vector.Vector{"A": 1}, Meta: Meta{MTime: 100, By: "A"}}
	exec := plain
	exec.Vector = vector.Vector{"A": 1, "B": 1}
	exec.Meta = Meta{Exec: true, MTime: 100, By: "B"}

	ops := Reconcile(idx("A", plain), idx("B", exec))
	if len(ops) != 1 || ops[0].Kind != OpSet || ops[0].Hash != "h1" || ops[0].Meta != exec.Meta || !vector.Equal(ops[0].Vector, exec.Vector) {
		t.Fatalf("made executable since: %+v", ops)
	}
	if ops := Reconcile(idx("B", exec), idx("A", plain)); len(ops) != 0 {
		t.Fatalf("an older version: %+v", ops)
	}

	// Concurrent versions with the same content: the winner's bit, on
	// both sides, and no conflict copy.
	plain.Vector = vector.Vector{"A": 2}
	plain.MTime = 200
	merged := vector.Vector{"A": 2, "B": 1}
	atA := Reconcile(idx("A", plain), idx("B", exec))
	if len(atA) != 1 || atA[0].Kind != OpMergeVector || !vector.Equal(atA[0].Vector, merged) {
		t.Fatalf("where the winner is: %+v", atA)
	}
	atB := Reconcile(idx("B", exec), idx("A", plain))
	if len(atB) != 1 || atB[0].Kind != OpSet || atB[0].Hash != "h1" || atB[0].Meta != plain.Meta || !vector.Equal(atB[0].Vector, merged) {
		t.Fatalf("where the loser is: %+v", atB)
	}

	// The same version with different bits, which no peer should send,
	// still settles on one, without an op that changes nothing.
	exec.Vector = plain.Vector
	if ops := Reconcile(idx("A", plain), idx("B", exec)); len(ops) != 0 {
		t.Fatalf("where the winner is: %+v", ops)
	}
	if ops := Reconcile(idx("B", exec), idx("A", plain)); len(ops) != 1 || ops[0].Kind != OpSet || ops[0].Meta != plain.Meta {
		t.Fatalf("where the loser is: %+v", ops)
	}
}

func TestOpsCarryTheVersionsMeta(t *testing.T) {
	m := Meta{Exec: true, MTime: 100, By: "B"}
	theirs := Entry{Path: "a.sh", Kind: KindFile, Hash: "h2", Vector: vector.Vector{"A": 1, "B": 1}, Meta: m}
	ours := Entry{Path: "a.sh", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1}}
	deleted := ours
	deleted.Deleted = true
	for name, local := range map[string]*Index{"new": idx("A"), "deleted here": idx("A", deleted), "older here": idx("A", ours)} {
		if ops := Reconcile(local, idx("B", theirs)); len(ops) != 1 || ops[0].Kind != OpSet || ops[0].Meta != m {
			t.Errorf("%s: %+v", name, ops)
		}
	}
	theirs.Deleted = true
	if ops := Reconcile(idx("A", ours), idx("B", theirs)); len(ops) != 1 || ops[0].Kind != OpDelete || ops[0].Meta != m {
		t.Errorf("deleted there: %+v", ops)
	}
}

func TestDeleteDominates(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1}})
	remote := idx("B", Entry{Path: "a.md", Deleted: true, Vector: vector.Vector{"A": 1, "B": 1}})
	ops := Reconcile(local, remote)
	if len(ops) != 1 || ops[0].Kind != OpDelete {
		t.Fatalf("%+v", ops)
	}
}

func TestConcurrentDeleteLosesToEdit(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Kind: KindFile, Hash: "h2", Vector: vector.Vector{"A": 2}})
	remote := idx("B", Entry{Path: "a.md", Deleted: true, Vector: vector.Vector{"A": 1, "B": 1}})
	ops := Reconcile(local, remote)
	if len(ops) != 1 || ops[0].Kind != OpMergeVector || ops[0].Hash != "h2" {
		t.Fatalf("edit must win concurrent delete: %+v", ops)
	}
}

func TestTombstoneDoesNotResurrectWhenDominating(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Deleted: true, Vector: vector.Vector{"A": 2, "B": 1}})
	remote := idx("B", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1, "B": 1}})
	ops := Reconcile(local, remote)
	if len(ops) != 0 {
		t.Fatalf("%+v", ops)
	}
}

func TestIncompleteNeverDeletes(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1}})
	remote := idx("B", Entry{Path: "a.md", Incomplete: true, Vector: vector.Vector{"B": 1}})
	ops := Reconcile(local, remote)
	if len(ops) != 0 {
		t.Fatalf("%+v", ops)
	}
}

func TestIdenticalHashMergesVector(t *testing.T) {
	local := idx("A", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"A": 1}})
	remote := idx("B", Entry{Path: "a.md", Kind: KindFile, Hash: "h1", Vector: vector.Vector{"B": 4}})
	ops := Reconcile(local, remote)
	if len(ops) != 1 || ops[0].Kind != OpMergeVector {
		t.Fatalf("%+v", ops)
	}
	if ops[0].Vector.Get("A") != 1 || ops[0].Vector.Get("B") != 4 {
		t.Fatalf("%v", ops[0].Vector)
	}
}

// A folder and a concurrent file at one path: the folder stays at the path
// on both devices, and the file goes to its conflict name.
func TestAFolderWinsOverAConcurrentFile(t *testing.T) {
	dir := Entry{Path: "Plans", Kind: KindDir, Vector: vector.Vector{"A": 1}, Meta: Meta{By: "A"}}
	file := Entry{Path: "Plans", Kind: KindFile, Hash: "ffff", Size: 4, Vector: vector.Vector{"B": 1}, Meta: Meta{MTime: 9, By: "B"}}
	for _, c := range []struct{ local, remote Entry }{{dir, file}, {file, dir}} {
		ops := Reconcile(idx("X", c.local), idx("Y", c.remote))
		if len(ops) != 1 {
			t.Fatalf("ops %+v", ops)
		}
		op := ops[0]
		if op.Kind != OpConflict || op.KindFile != KindDir || op.Hash != "" ||
			op.ConflictKind != KindFile || op.ConflictHash != "ffff" || op.ConflictPath != ConflictPath("Plans", "ffff") {
			t.Fatalf("local %s: %+v", c.local.Kind, op)
		}
	}
}

// Two devices that each made the same folder merge their versions.
func TestTheSameFolderOnTwoDevicesMerges(t *testing.T) {
	a := Entry{Path: "Inbox", Kind: KindDir, Vector: vector.Vector{"A": 1}}
	b := Entry{Path: "Inbox", Kind: KindDir, Vector: vector.Vector{"B": 1}}
	ops := Reconcile(idx("A", a), idx("B", b))
	if len(ops) != 1 || ops[0].Kind != OpMergeVector || !vector.Equal(ops[0].Vector, vector.Vector{"A": 1, "B": 1}) {
		t.Fatalf("ops %+v", ops)
	}
}

// A conflict name fits in what file systems take, keeps the extension, and
// is cut only between characters.
func TestConflictPathsFit(t *testing.T) {
	hash := strings.Repeat("0123456789abcdef", 4)
	for _, orig := range []string{
		"a.md",
		"D/b",
		"D/" + strings.Repeat("a", 252) + ".md",
		"D/" + strings.Repeat("語", 84) + ".md",
		strings.Repeat("a", 251) + ".key",
		"." + strings.Repeat("e", 254),
	} {
		names := ConflictPaths(orig, hash)
		if names[0] != ConflictPath(orig, hash) {
			t.Errorf("the first name of %.20q is %q, not ConflictPath's %q", orig, names[0], ConflictPath(orig, hash))
		}
		seen := map[string]bool{orig: true}
		for _, p := range names {
			name := path.Base(p)
			if seen[p] || path.Dir(p) != path.Dir(orig) || len(name) > 255 || !utf8.ValidString(name) || !IsConflictName(p) {
				t.Errorf("%.20q gets the conflict name %q (%d bytes)", orig, p, len(name))
			}
			if ext := path.Ext(orig); ext != "" && len(ext) < 10 && path.Ext(p) != ext {
				t.Errorf("%.20q gets the conflict name %q, without its extension", orig, p)
			}
			seen[p] = true
		}
	}
}

// Where the losing version goes depends on what its conflict name holds.
// Both devices settle that alike.
func TestWhereAConflictCopyGoes(t *testing.T) {
	loser, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	names := ConflictPaths("n.md", loser)
	file := func(p, hash string, v vector.Vector) Entry {
		return Entry{Path: p, Kind: KindFile, Hash: hash, Vector: v, Meta: Meta{MTime: 1}}
	}
	mine := file("n.md", strings.Repeat("c", 64), vector.Vector{"A": 2, "B": 1})
	mine.MTime = 2
	theirs := file("n.md", loser, vector.Vector{"A": 1, "B": 2})
	base := vector.Vector{"A": 5, "B": 5}
	edited := vector.Vector{"A": 5, "B": 6}
	gone := func(v vector.Vector) Entry {
		return Entry{Path: names[0], Kind: KindFile, Hash: loser, Deleted: true, Vector: v}
	}
	for name, c := range map[string]struct {
		local, remote []Entry
		want          string
		// newer is what the copy's version must be newer than, if any.
		newer vector.Vector
	}{
		"nothing there":              {nil, nil, names[0], nil},
		"the same content on both":   {[]Entry{file(names[0], loser, base)}, []Entry{file(names[0], loser, base)}, names[0], nil},
		"an edited copy here":        {[]Entry{file(names[0], other, edited)}, []Entry{file(names[0], loser, base)}, names[1], nil},
		"an edited copy there":       {[]Entry{file(names[0], loser, base)}, []Entry{file(names[0], other, edited)}, names[1], nil},
		"a copy deleted there":       {[]Entry{file(names[0], loser, base)}, []Entry{gone(edited)}, names[0], edited},
		"a copy deleted on both":     {[]Entry{gone(edited)}, []Entry{gone(edited)}, names[0], edited},
		"two names taken by edits":   {[]Entry{file(names[0], other, base), file(names[1], other, base)}, nil, names[2], nil},
		"a copy not downloaded here": {[]Entry{{Path: names[0], Kind: KindFile, Incomplete: true, Vector: base}}, nil, names[0], base},
	} {
		t.Run(name, func(t *testing.T) {
			a := idx("A", append([]Entry{mine}, c.local...)...)
			b := idx("B", append([]Entry{theirs}, c.remote...)...)
			var vs []vector.Vector
			for _, ops := range [][]Op{Reconcile(a, b), Reconcile(b, a)} {
				var conflict *Op
				for i, op := range ops {
					if op.Kind == OpConflict {
						conflict = &ops[i]
					}
				}
				if conflict == nil || conflict.ConflictPath != c.want || conflict.ConflictHash != loser {
					t.Fatalf("ops %+v; want the losing version at %s", ops, c.want)
				}
				for _, op := range ops {
					if op.Path == c.want {
						t.Fatalf("another op touches the copy: %+v", op)
					}
				}
				if len(conflict.ConflictVector) == 0 || c.newer != nil && (!vector.Dominates(conflict.ConflictVector, c.newer) || vector.Equal(conflict.ConflictVector, c.newer)) {
					t.Fatalf("the copy has version %v; want one newer than %v", conflict.ConflictVector, c.newer)
				}
				vs = append(vs, conflict.ConflictVector)
			}
			if !vector.Equal(vs[0], vs[1]) {
				t.Fatalf("the two devices give the copy versions %v and %v", vs[0], vs[1])
			}
		})
	}
}
