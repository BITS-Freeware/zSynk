package apply

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// at calls f the next time hook is called, once.
func at(t *testing.T, hook *func(string), f func()) {
	t.Helper()
	was := *hook
	t.Cleanup(func() { *hook = was })
	*hook = func(string) {
		*hook = was
		f()
	}
}

// saves are the ways an app saves a file: in place, or to a new file it
// renames over the old one.
func (f *fixture) saves() map[string]func(rel, data string) {
	return map[string]func(rel, data string){
		"in place": f.write,
		"by rename": func(rel, data string) {
			tmp := filepath.Join(f.t.TempDir(), "save")
			must(f.t, os.WriteFile(tmp, []byte(data), 0o600))
			must(f.t, os.Rename(tmp, f.abs(rel)))
		},
	}
}

// withoutExchange makes every rename but a plain one fail, as on a file
// system that has none.
func withoutExchange(t *testing.T) {
	was := renameWith
	t.Cleanup(func() { renameWith = was })
	renameWith = func(int, string, int, string, renameKind) error { return errors.ErrUnsupported }
}

func (f *fixture) wantDeferred(op reconcile.Op) {
	f.t.Helper()
	deferred, err := f.env.Apply([]reconcile.Op{op}, f.idx)
	if err != nil || !slices.Equal(deferred, []string{op.Path}) {
		f.t.Fatalf("deferred %q, %v; want %s left for the next scan", deferred, err, op.Path)
	}
	f.wantNoStaging()
}

// A file saved between the last look at it and the rename that replaces it
// used to be overwritten without a trace: it was in no version, on no
// device, and no one was told.
func TestASaveAsTheFileIsReplacedStays(t *testing.T) {
	for _, how := range []string{"in place", "by rename"} {
		t.Run(how, func(t *testing.T) {
			f := newFixture(t)
			f.file("a.md", "mine")
			at(t, &beforeMove, func() { f.saves()[how]("a.md", "saved just now") })
			f.wantDeferred(set("a.md", f.blob("theirs")))
			if got := f.read("a.md"); got != "saved just now" {
				t.Fatalf("a.md holds %q; the save is gone", got)
			}
		})
	}
}

// Each save counts, also one that lands on the content just put in place,
// before it's taken back.
func TestTwoSavesAsTheFileIsReplaced(t *testing.T) {
	f := newFixture(t)
	f.file("a.md", "mine")
	save := f.saves()["by rename"]
	at(t, &beforeMove, func() { save("a.md", "saved just now") })
	at(t, &afterMove, func() { save("a.md", "saved again") })
	f.wantDeferred(set("a.md", f.blob("theirs")))
	if got := f.read("a.md"); got != "saved again" {
		t.Fatalf("a.md holds %q; want the last save", got)
	}
}

func TestASaveAsTheFileIsDeletedStays(t *testing.T) {
	for _, how := range []string{"in place", "by rename"} {
		t.Run(how, func(t *testing.T) {
			f := newFixture(t)
			f.file("a.md", "mine")
			at(t, &beforeMove, func() { f.saves()[how]("a.md", "saved just now") })
			f.wantDeferred(del("a.md"))
			if got := f.read("a.md"); got != "saved just now" {
				t.Fatalf("a.md holds %q; the save is gone", got)
			}
		})
	}
}

// The same goes for a package, which apps save by writing the files in it.
func TestASaveAsAPackageIsReplacedOrDeletedStays(t *testing.T) {
	for name, exchange := range map[string]bool{"one step": true, "two steps": false} {
		t.Run(name, func(t *testing.T) {
			if !exchange {
				withoutExchange(t)
			}
			f := newFixture(t)
			f.pkg("T.key", map[string]string{"Index": "mine", "Data/a": "a"})
			save := func() { f.write("T.key/Data/b", "saved just now") }
			at(t, &beforeMove, save)
			f.wantDeferred(set("T.key", f.manifest(map[string]string{"Index": "theirs"})))
			if f.read("T.key/Index") != "mine" || f.read("T.key/Data/b") != "saved just now" {
				t.Fatalf("the package holds %v", tree(t, f.abs("T.key")))
			}
			must(t, os.Remove(f.abs("T.key/Data/b")))
			at(t, &beforeMove, save)
			f.wantDeferred(del("T.key"))
			if f.read("T.key/Index") != "mine" || f.read("T.key/Data/b") != "saved just now" {
				t.Fatalf("the package holds %v", tree(t, f.abs("T.key")))
			}
		})
	}
}

// A file made at the last moment where a peer's new file goes stays too.
func TestAFileMadeAsAnotherArrivesStays(t *testing.T) {
	f := newFixture(t)
	at(t, &beforeMove, func() { f.write("new.md", "made just now") })
	f.wantDeferred(set("new.md", f.blob("theirs")))
	if got := f.read("new.md"); got != "made just now" {
		t.Fatalf("new.md holds %q", got)
	}
}

// One deleted at the last moment isn't an error; the next scan finds it.
func TestAFileDeletedAsItIsReplaced(t *testing.T) {
	f := newFixture(t)
	f.file("a.md", "mine")
	at(t, &beforeMove, func() { must(t, os.Remove(f.abs("a.md"))) })
	f.wantDeferred(set("a.md", f.blob("theirs")))
	if f.exists("a.md") {
		t.Fatal("a.md came back")
	}
	f.file("b.md", "mine")
	at(t, &beforeMove, func() { must(t, os.Remove(f.abs("b.md"))) })
	f.wantDeferred(del("b.md"))
}

// Everything still applies on a file system that can't exchange two paths.
func TestApplyWithoutExchange(t *testing.T) {
	withoutExchange(t)
	f := newFixture(t)
	f.file("a.md", "mine")
	f.pkg("T.key", map[string]string{"Index": "mine", "Data/a": "a"})
	f.file("gone.md", "mine")
	f.apply(set("a.md", f.blob("theirs")), set("new.md", f.blob("new")),
		set("T.key", f.manifest(map[string]string{"Index": "theirs"})), del("gone.md"))
	f.wantNoStaging()
	if f.read("a.md") != "theirs" || f.read("new.md") != "new" || f.read("T.key/Index") != "theirs" || f.exists("T.key/Data/a") || f.exists("gone.md") {
		t.Fatalf("the library holds %v", tree(t, f.root))
	}
	f.wantSnapshot("a.md", "mine")
}
