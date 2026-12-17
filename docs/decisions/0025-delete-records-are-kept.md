# 0025: Delete records are kept

Date: 2026-12-17

## Context

A delete is recorded in a library's index as a tombstone: the path, marked deleted, with the version vector of the delete. Tombstones are never removed, so an index grows with every path ever deleted, and a device reads at most 1,048,576 paths in a peer's index. A library whose index holds more stops syncing, with an error on each peer.

Removing a tombstone is not safe on its own. If a device forgets a delete while a peer still holds it, the next time a file appears at that path here, its vector starts again from nothing, and the peer's tombstone reads as newer. The peer sends the delete back, and the new file goes to the vault and is removed: a delete the user never made. A device that was offline when the delete happened and comes back with the old file would also bring it back, which is the safer failure, but still a surprise. Every device would have to know that every other device has seen a delete before any could forget it, or start counting under a new replica key each time it forgets some, which makes every vector longer for good.

## Decision

Tombstones are kept. Status reports how many paths each library's index holds and how many of them are deletes, and `synk doctor` warns when an index passes three quarters of the 1,048,576 paths a device reads.

Forgetting deletes waits for a design that can't remove a file the user made, such as one where devices agree a delete has been seen everywhere before any forgets it.

## Consequences

- No delete is ever undone, and no new file is ever removed, because a device forgot a delete.
- A library that deletes many distinct paths, over years, can reach the limit. Doctor says so long before it does.
- Most churn comes from files apps create and delete on their own, which presets and ignore patterns keep out of the index.
