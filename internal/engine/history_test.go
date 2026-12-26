package engine

import (
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/BITS-Freeware/zSynk/internal/config"
	"github.com/BITS-Freeware/zSynk/internal/fsmeta"
	"github.com/BITS-Freeware/zSynk/internal/reconcile"
)

// Three devices share a library while people write, delete, and move files
// and folders on each, ignore a folder for a while, and sync now and then,
// in any order. Once everything has synced, the devices hold the same, and
// every content someone wrote is still in the library, unless a person
// replaced or deleted it on a device that had it.
//
// The steps come from the seed; which version wins a conflict can differ
// from run to run. HistoriesEnv runs others, such as "0 2000 60" for 2,000
// histories of 60 steps from seed 0, or "151 1 60" for one that failed.
const HistoriesEnv = "SYNK_TEST_HISTORIES"

func TestHistoriesLoseNothing(t *testing.T) {
	// The extra seeds are histories that lost a file once.
	runHistories(t, false, []int{57, 224, 457, 462, 475, 477, 542, 545, 599})
}

// The same with people who also change the case of names, which is one file
// on a volume that folds case, as Macs have, and two on others. The test
// runs on what the system's temporary folder is on. Where that folds case,
// SYNK_CASE_SENSITIVE_DIR gives every other history a device that doesn't.
func TestHistoriesWithChangesOfCaseLoseNothing(t *testing.T) {
	runHistories(t, true, nil)
}

func runHistories(t *testing.T, cases bool, extra []int) {
	from, count, steps := 0, 32, 60
	if testing.Short() {
		count = 8
	}
	seeds := extra
	if s := os.Getenv(HistoriesEnv); s != "" {
		if _, err := fmt.Sscan(s, &from, &count, &steps); err != nil {
			t.Fatalf("%s=%q; want a first seed, a number of histories, and a number of steps", HistoriesEnv, s)
		}
		seeds = nil
	}
	for seed := from; seed < from+count; seed++ {
		seeds = append(seeds, seed)
	}
	for _, seed := range seeds {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			runHistory(t, uint64(seed), steps, cases)
		})
	}
}

// world is one history: three devices, and what the people using them did.
type world struct {
	t     *testing.T
	r     *rand.Rand
	nodes []*Node
	dirs  []string
	// ignoring says which devices ignore the folder D.
	ignoring [3]bool
	// cases says that people change the case of names, and folds which
	// devices' volumes fold case.
	cases bool
	folds [3]bool
	// made is every content written once, and gone those a person replaced
	// or deleted on a device that had them.
	made []string
	gone map[string]bool
	// content is each content by its hash in the index.
	content map[string]string
	log     []string
}

func (w *world) say(f string, a ...any) { w.log = append(w.log, fmt.Sprintf(f, a...)) }

// tree is what a device's library holds: files' content by path, a
// package's by the package's path, and "/" for a folder.
func tree(t *testing.T, dir string) map[string]string {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		switch {
		case rel == ".":
			return nil
		case rel == ".synk":
			return fs.SkipDir
		case d.IsDir() && path.Ext(rel) == ".key":
			b, _ := os.ReadFile(filepath.Join(p, "Index"))
			out[rel] = string(b)
			return fs.SkipDir
		case d.IsDir():
			out[rel] = "/"
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = string(b)
		return err
	})
	must(t, err)
	return out
}

// supersede notes that a person is about to replace or delete rel on
// device i, and with it all it holds.
func (w *world) supersede(i int, rel string) {
	rel = w.actual(i, rel)
	for p, c := range tree(w.t, w.dirs[i]) {
		if (p == rel || strings.HasPrefix(p, rel+"/")) && c != "/" {
			w.gone[c] = true
		}
	}
}

// supersedeKnown notes what device i knew at rel before it ignored rel:
// a file put there is an edit of that, even if the device had taken its
// copy away in between.
func (w *world) supersedeKnown(i int, rel string) {
	if !w.ignored(i, rel) {
		return
	}
	ix, err := w.nodes[i].ExportIndex("notes")
	must(w.t, err)
	for p, e := range ix.Entries {
		if (p == rel || strings.HasPrefix(p, rel+"/") || strings.HasPrefix(rel, p+"/")) && !e.Deleted {
			w.gone[w.content[e.Hash]] = true
		}
	}
}

// learn records which content each hash in device i's index stands for.
func (w *world) learn(i int) {
	ix, err := w.nodes[i].ExportIndex("notes")
	must(w.t, err)
	have := tree(w.t, w.dirs[i])
	for p, e := range ix.Entries {
		if !e.Deleted && !e.Incomplete && have[p] != "" && have[p] != "/" {
			w.content[e.Hash] = have[p]
		}
	}
}

var simPaths = []string{"a.md", "b.md", "D/a.md", "D/b.md", "D/E/c.md", "F/x.md", "P.key", "D/Q.key", "D/E", "F"}

// pick is a path to do something to on device i: one that's there, such as
// a conflict copy, or one of simPaths.
func (w *world) pick(i int) string {
	if have := slices.Sorted(maps.Keys(tree(w.t, w.dirs[i]))); len(have) > 0 && w.r.IntN(2) == 0 {
		return have[w.r.IntN(len(have))]
	}
	p := simPaths[w.r.IntN(len(simPaths))]
	if w.cases && w.r.IntN(4) == 0 {
		p = w.actual(i, recase(p))
	}
	return w.actual(i, p)
}

// actual is rel as device i spells it: where its volume folds case, the
// names of what's there may differ in case from rel's.
func (w *world) actual(i int, rel string) string {
	if !w.folds[i] {
		return rel
	}
	dir, name := path.Split(rel)
	if dir != "" {
		dir = w.actual(i, strings.TrimSuffix(dir, "/"))
	}
	ents, _ := os.ReadDir(filepath.Join(w.dirs[i], dir))
	for _, e := range ents {
		if strings.EqualFold(e.Name(), name) {
			name = e.Name()
		}
	}
	return path.Join(dir, name)
}

// recase is rel with another case of its last name.
func recase(rel string) string {
	dir, name := path.Split(rel)
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if up := strings.ToUpper(stem); up != stem {
		return dir + up + ext
	}
	return dir + strings.ToLower(stem) + ext
}

// changeCase gives something on device i another case of its name, as a
// person would. Where the volume tells case apart and the new name is
// something else, nothing happens.
func (w *world) changeCase(i int) {
	have := slices.Sorted(maps.Keys(tree(w.t, w.dirs[i])))
	if len(have) == 0 {
		return
	}
	from := have[w.r.IntN(len(have))]
	to := recase(from)
	if _, err := os.Lstat(filepath.Join(w.dirs[i], to)); err == nil && !w.folds[i] {
		return
	}
	must(w.t, os.Rename(filepath.Join(w.dirs[i], from), filepath.Join(w.dirs[i], to)))
	w.say("%d mv %s %s", i, from, to)
}

// blocked reports whether a folder on the way to rel is a file or package.
func (w *world) blocked(i int, rel string) bool {
	for d := path.Dir(rel); d != "."; d = path.Dir(d) {
		if st, err := os.Stat(filepath.Join(w.dirs[i], d)); err == nil && !st.IsDir() || path.Ext(d) == ".key" {
			return true
		}
	}
	return false
}

// ignored reports whether device i ignores rel: "/D/" matches a folder
// named D and all in it, not a file of that name.
func (w *world) ignored(i int, rel string) bool {
	if !w.ignoring[i] || rel != "D" && !strings.HasPrefix(rel, "D/") {
		return false
	}
	st, err := os.Stat(filepath.Join(w.dirs[i], "D"))
	return err != nil || st.IsDir()
}

// put writes content at rel on device i, over what's there: a file, or a
// package for a name that is one.
func (w *world) put(i int, rel, content string) {
	full := filepath.Join(w.dirs[i], rel)
	if w.blocked(i, rel) || w.ignored(i, "D") && rel == "D" {
		return
	}
	w.supersede(i, rel)
	w.supersedeKnown(i, rel)
	must(w.t, os.RemoveAll(full))
	if path.Ext(rel) == ".key" {
		must(w.t, os.MkdirAll(filepath.Join(full, "Data"), 0o700))
		must(w.t, os.WriteFile(filepath.Join(full, "Data", "s"), []byte("static"), 0o600))
		full = filepath.Join(full, "Index")
	}
	must(w.t, os.MkdirAll(filepath.Dir(full), 0o700))
	must(w.t, os.WriteFile(full, []byte(content), 0o600))
	w.say("%d put %s %s", i, rel, content)
}

// step does one thing on one device.
func (w *world) step() {
	i := w.r.IntN(len(w.nodes))
	if w.cases && w.r.IntN(8) == 0 {
		w.changeCase(i)
		return
	}
	switch k := w.r.IntN(100); {
	case k < 30:
		c := "c" + strconv.Itoa(len(w.made))
		p := w.pick(i)
		w.made = append(w.made, c)
		w.put(i, p, c)
		if !slices.Contains(slices.Collect(maps.Values(tree(w.t, w.dirs[i]))), c) {
			w.gone[c] = true
		}
	case k < 36: // a content used again and again
		w.put(i, w.pick(i), "same"+strconv.Itoa(w.r.IntN(2)))
	case k < 48:
		p := w.pick(i)
		if w.blocked(i, p) {
			return
		}
		if w.ignored(i, p) {
			// Taking an ignored path off this device deletes only what no
			// other device has.
			others := map[string]bool{}
			for j := range w.nodes {
				if j != i {
					for q, c := range tree(w.t, w.dirs[j]) {
						others[q+"="+c] = true
					}
				}
			}
			for q, c := range tree(w.t, w.dirs[i]) {
				if (q == p || strings.HasPrefix(q, p+"/")) && !others[q+"="+c] {
					w.gone[c] = true
				}
			}
		} else {
			w.supersede(i, p)
		}
		must(w.t, os.RemoveAll(filepath.Join(w.dirs[i], p)))
		w.say("%d rm %s", i, p)
	case k < 56:
		from, to := w.pick(i), w.pick(i)
		if from == to || strings.HasPrefix(to, from+"/") || strings.HasPrefix(from, to+"/") || path.Ext(from) != path.Ext(to) {
			return
		}
		if _, ok := tree(w.t, w.dirs[i])[from]; !ok {
			return
		}
		if st, err := os.Stat(filepath.Join(w.dirs[i], path.Dir(to))); err != nil || !st.IsDir() || strings.Contains(path.Dir(to), ".key") {
			return
		}
		if w.blocked(i, to) || w.blocked(i, from) || w.ignored(i, "D") && (from == "D" || to == "D") {
			return
		}
		w.supersede(i, to)
		w.supersedeKnown(i, to)
		if w.ignored(i, to) {
			w.supersede(i, from)
		}
		must(w.t, os.RemoveAll(filepath.Join(w.dirs[i], to)))
		must(w.t, os.Rename(filepath.Join(w.dirs[i], from), filepath.Join(w.dirs[i], to)))
		w.say("%d mv %s %s", i, from, to)
	case k < 60:
		p := []string{"D/E", "F", "G", "D"}[w.r.IntN(4)]
		_, err := os.Lstat(filepath.Join(w.dirs[i], p))
		if os.MkdirAll(filepath.Join(w.dirs[i], p), 0o700) == nil {
			if err != nil && w.ignored(i, p) {
				// A folder made where an ignored file was replaces it, as a
				// file put there does (see supersedeKnown).
				ix, err := w.nodes[i].ExportIndex("notes")
				must(w.t, err)
				if e, ok := ix.Entries[p]; ok && !e.Deleted && e.Kind != reconcile.KindDir {
					w.gone[w.content[e.Hash]] = true
				}
			}
			w.say("%d mkdir %s", i, p)
		}
	case k < 63:
		w.nodes[i] = reopen(w.t, w.nodes[i])
		w.nodes[i].PackageSettle = 0
		w.say("%d reopen", i)
	case k < 65 && w.cases:
		// An ignore pattern matches by case, so what it says of a folder
		// whose case changes is for TestFolderRenameKeepsWhatIsIgnored.
	case k < 65:
		w.ignoring[i] = !w.ignoring[i]
		w.setIgnore(i)
	case k < 67:
		_, err := w.nodes[i].ScanLibrary("notes")
		must(w.t, err)
		w.say("%d scan", i)
	default:
		j := (i + 1 + w.r.IntN(len(w.nodes)-1)) % len(w.nodes)
		w.pull(i, j)
		if w.r.IntN(2) == 0 {
			w.pull(j, i)
		}
	}
}

// setIgnore gives device i the ignore patterns ignoring says it has.
func (w *world) setIgnore(i int) {
	var patterns []string
	if w.ignoring[i] {
		patterns = []string{"/D/"}
	}
	must(w.t, w.nodes[i].SetLibraryIgnore("notes", patterns))
	_, err := w.nodes[i].ScanLibrary("notes")
	must(w.t, err)
	w.say("%d ignores D: %v", i, w.ignoring[i])
}

// pull has device i take what device j has.
func (w *world) pull(i, j int) {
	from, err := w.nodes[j].ExportIndex("notes")
	must(w.t, err)
	w.say("%d pulls from %d", i, j)
	if err := w.nodes[i].PullFrom(from, w.nodes[j].GetBlob); err != nil {
		w.say("  err: %v", err)
	}
	w.learn(i)
	w.say("  %d: %v", i, tree(w.t, w.dirs[i]))
}

// answerHeld confirms or restores the deletes the brake holds.
func (w *world) answerHeld() {
	for i, n := range w.nodes {
		held := n.HeldDeletes("notes")
		if len(held) == 0 {
			continue
		}
		var err error
		if w.r.IntN(2) == 0 {
			_, err = n.ConfirmDeletes("notes", held)
			w.say("%d confirms %v", i, held)
		} else {
			_, err = n.RestoreDeletes("notes")
			w.say("%d restores %v", i, held)
		}
		if err != nil {
			w.say("  err: %v", err)
		}
	}
}

func runHistory(t *testing.T, seed uint64, steps int, cases bool) {
	w := &world{t: t, cases: cases, r: rand.New(rand.NewPCG(seed, 1)), gone: map[string]bool{}, content: map[string]string{}}
	for i := 0; i < 3; i++ {
		n := openNode(t, "n"+strconv.Itoa(i))
		n.PackageSettle = 0
		root := t.TempDir()
		if cs := os.Getenv("SYNK_CASE_SENSITIVE_DIR"); cs != "" && cases && i == 0 && seed%2 == 1 {
			var err error
			root, err = os.MkdirTemp(cs, "history")
			must(t, err)
			defer os.RemoveAll(root)
		}
		w.folds[i] = cases && fsmeta.FoldsCase(root)
		dir := filepath.Join(root, "notes")
		for _, o := range w.nodes {
			must(t, Pair(n, o))
		}
		must(t, n.EnableLibrary(config.Library{ID: "notes", Preset: "custom", Path: dir, ShareAll: true}))
		w.nodes, w.dirs = append(w.nodes, n), append(w.dirs, dir)
	}
	defer func() {
		if t.Failed() {
			for _, l := range w.log {
				t.Log(l)
			}
		}
	}()
	for range steps {
		w.step()
	}
	w.say("--- settling")
	for i := range w.nodes {
		w.ignoring[i] = false
		w.setIgnore(i)
	}
	var last string
	for round := 0; ; round++ {
		for i := range w.nodes {
			for j := range w.nodes {
				if i != j {
					w.pull(i, j)
				}
			}
		}
		w.answerHeld()
		var trees []map[string]string
		for _, d := range w.dirs {
			trees = append(trees, tree(t, d))
		}
		now := fmt.Sprint(trees)
		if now == last && w.agree(trees) {
			live := map[string]bool{}
			for _, tr := range trees {
				for _, c := range tr {
					live[c] = true
				}
			}
			for _, c := range w.made {
				if !w.gone[c] && !live[c] {
					t.Errorf("seed %d: %s is lost", seed, c)
				}
			}
			return
		}
		if round == 12 {
			t.Errorf("seed %d: no convergence", seed)
			return
		}
		last = now
	}
}

// agree reports whether the devices hold the same. Where volumes fold case,
// devices may still spell a name differently. A device that tells case apart
// can hold a folder and a file, or two files, whose names are one name on
// the others, so it's only compared with others like it.
func (w *world) agree(trees []map[string]string) bool {
	seen := map[bool]map[string]string{}
	for i, tr := range trees {
		folds := w.folds[i]
		if folds {
			by := map[string]string{}
			for p, c := range tr {
				by[reconcile.FoldKey(p)] = c
			}
			tr = by
		}
		if seen[folds] != nil && !maps.Equal(seen[folds], tr) {
			return false
		}
		seen[folds] = tr
	}
	return true
}
