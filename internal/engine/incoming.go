package engine

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/BITS-Freeware/zSynk/internal/reconcile"
	"github.com/BITS-Freeware/zSynk/internal/vector"
)

// tooManyDeletes is the brake's rule, the same for deletes a scan finds
// and deletes a peer sends: more than brakeMax, or more than a tenth of
// the library and at least brakeMin.
func tooManyDeletes(lossy, live int) bool {
	return lossy >= brakeMin && (lossy > brakeMax || lossy*10 > live)
}

// brakeIncomingLocked holds the deletes in ops, which make this device
// match remote, when they would remove too many files' content at once:
// the brake a scan applies to deletes found here, applied to deletes a
// peer sends (decision 0021). It returns ops without the held deletes, and
// records them, by library and device, for the user to confirm or
// restore. A delete whose content stays in the library, as when a folder
// moved, doesn't count.
func (n *Node) brakeIncomingLocked(id string, local, remote *reconcile.Index, ops []reconcile.Op) []reconcile.Op {
	if remote == nil || local == nil {
		return ops
	}
	deleting := map[string]bool{}
	for _, op := range ops {
		if op.Kind == reconcile.OpDelete {
			deleting[op.Path] = true
		}
	}
	if len(deleting) == 0 {
		n.setHeldInLocked(id, remote.DeviceID, nil)
		return ops
	}
	kept := map[string]bool{}
	for _, e := range remote.Entries {
		if !e.Deleted && e.Hash != "" {
			kept[e.Hash] = true
		}
	}
	for p, e := range local.Entries {
		if !e.Deleted && !deleting[p] && e.Hash != "" {
			kept[e.Hash] = true
		}
	}
	var lossy []reconcile.Op
	for _, op := range ops {
		if op.Kind == reconcile.OpDelete && op.KindFile != reconcile.KindDir && !kept[op.Hash] {
			lossy = append(lossy, op)
		}
	}
	if !tooManyDeletes(len(lossy), liveFiles(local)) {
		n.setHeldInLocked(id, remote.DeviceID, nil)
		return ops
	}
	n.setHeldInLocked(id, remote.DeviceID, lossy)
	held := map[string]bool{}
	for _, op := range lossy {
		held[op.Path] = true
	}
	return slices.DeleteFunc(ops, func(op reconcile.Op) bool {
		return op.Kind == reconcile.OpDelete && held[op.Path] || replacesHeldFolder(op, local, held)
	})
}

// replacesHeldFolder reports whether op would replace a folder here that
// holds deletes the brake is holding. It waits with them: replacing the
// folder needs it empty, and until they're confirmed, it isn't.
func replacesHeldFolder(op reconcile.Op, local *reconcile.Index, held map[string]bool) bool {
	if op.Kind != reconcile.OpSet || op.KindFile == reconcile.KindDir {
		return false
	}
	if e, ok := local.Entries[op.Path]; !ok || e.Deleted || e.Kind != reconcile.KindDir {
		return false
	}
	for p := range held {
		if strings.HasPrefix(p, op.Path+"/") {
			return true
		}
	}
	return false
}

// setHeldInLocked records the deletes held from device in library id,
// telling the user when they change.
func (n *Node) setHeldInLocked(id, device string, ops []reconcile.Op) {
	before := n.heldIn[id][device]
	if len(ops) == 0 {
		if before != nil {
			delete(n.heldIn[id], device)
		}
		return
	}
	if n.heldIn[id] == nil {
		n.heldIn[id] = map[string][]reconcile.Op{}
	}
	n.heldIn[id][device] = ops
	if !sameSet(opPaths(ops), opPaths(before)) {
		name := device
		if p := n.Config.PeerByID(device); p != nil {
			name = p.Name
		}
		n.Log.Warn("holding deletes a device sent until they're confirmed", "library", id, "device", name, "count", len(ops))
		n.publish("deletes", id, device, "warning", fmt.Sprintf("%d deletes from %s are held until you confirm or restore them", len(ops), name))
	}
}

func opPaths(ops []reconcile.Op) []string {
	out := make([]string, 0, len(ops))
	for _, op := range ops {
		out = append(out, op.Path)
	}
	return out
}

// incomingLocked is the deletes held from every device in library id, by
// path. When two devices sent a delete of one path, the newer one stands.
func (n *Node) incomingLocked(id string) map[string]reconcile.Op {
	out := map[string]reconcile.Op{}
	for _, device := range slices.Sorted(maps.Keys(n.heldIn[id])) {
		for _, op := range n.heldIn[id][device] {
			if have, ok := out[op.Path]; !ok || vector.Dominates(op.Vector, have.Vector) {
				out[op.Path] = op
			}
		}
	}
	return out
}

// allHeldLocked lists every delete held in library id, found here or sent
// by a peer, sorted.
func (n *Node) allHeldLocked(id string) []string {
	set := setOf(n.held[id])
	for p := range n.incomingLocked(id) {
		set[p] = true
	}
	return slices.Sorted(maps.Keys(set))
}

// applyIncomingLocked applies the held deletes from peers in library id,
// and keeps the copies they leave in the vault held until the user
// releases them. A file that changed here since its delete was held stays:
// the delete no longer covers it.
func (n *Node) applyIncomingLocked(id string, held map[string]reconcile.Op) error {
	if _, err := n.scanLocked(id); err != nil {
		return err
	}
	delete(n.heldIn, id)
	local := n.indexes[id]
	var ops []reconcile.Op
	mass := map[string]bool{}
	for _, p := range slices.Sorted(maps.Keys(held)) {
		op := held[p]
		e, ok := local.Entries[p]
		if !ok || e.Deleted || !vector.Dominates(op.Vector, e.Vector) {
			continue
		}
		op.KindFile, op.Hash, op.Size = e.Kind, e.Hash, e.Size
		ops = append(ops, op)
		mass[p] = true
	}
	if len(ops) == 0 {
		return nil
	}
	lib := n.Config.LibraryByID(id)
	env, done, err := n.openEnvLocked(lib)
	if err != nil {
		return err
	}
	defer done()
	env.MassDelete = mass
	_, applyErr := env.Apply(ops, local)
	if applyErr == nil {
		n.Log.Info("applied confirmed deletes", "library", id, "count", len(ops))
	}
	return errors.Join(applyErr, n.saveIndex(local))
}

// restoreIncomingLocked keeps the files whose deletes peers sent to
// library id and this device holds: each gets a version newer than the
// delete, so the next sync sends it back to the devices that deleted it.
func (n *Node) restoreIncomingLocked(id string, held map[string]reconcile.Op) error {
	delete(n.heldIn, id)
	local := n.indexes[id]
	replica := n.binds[id].Replica
	for p, op := range held {
		e, ok := local.Entries[p]
		if !ok || e.Deleted {
			continue
		}
		e.Vector = vector.Merge(e.Vector, op.Vector).Bump(replica)
		e.By = n.Device.DeviceID
		local.Entries[p] = e
	}
	return n.saveIndex(local)
}
