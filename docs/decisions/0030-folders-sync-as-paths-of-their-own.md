# 0030: Folders sync as paths of their own

Date: 2026-12-20

## Context

The index held only files and packages, so a folder existed on a device only as the place its files were. An empty folder never reached another device. When a peer deleted the last file in a folder, the receiving device removed the folder as well, while the peer kept it, so the two trees differed (the audit's E5). The maintainer chose to sync folders.

A folder is unlike a file in three ways. It holds other paths, so it can't be moved aside to a conflict name, or replaced, without moving or removing what's in it. Systems leave files in folders on their own, such as Finder's `.DS_Store`, which zSynk never syncs. And a folder's modification time changes whenever what it holds changes.

## Decision

Every folder in a library is an index entry of kind `dir`, with no content: no hash, size, parts, executable bit, or modification time. Its version changes when the folder is made or deleted, never when what it holds changes. The scan records each folder it walks, and leaves out the ones it already skips (ignored, on another volume, a package, an app library, or not downloaded). Packages stay single entries.

- **Making.** A device makes a folder that's missing. A folder already there is the one wanted, unless it's another spelling of a folder the index holds, on a volume that folds case.
- **Deleting.** A device removes a folder only once it's empty, with `rmdir`, which fails if anything is in it. The files a system leaves in folders, `.DS_Store`, `Thumbs.db`, and `._` files, which the global ignore patterns keep out of every library, go with the folder; nothing else does. A folder that still holds something stays, and the delete waits for the next sync. Within a sync, folders are removed after the files they held, the deepest first. Deleting the last file in a folder no longer removes the folder.
- **Folders and files at one path.** A folder wins over a concurrent file or package, and the file or package goes to its conflict name. A newer file or package replaces a folder only once the folder is empty, after the sync's deletes. If the folder still holds something, the device keeps it, puts the file or package beside it under its conflict name, and records the newer version at the path, so its next scan, which finds a folder there, records the folder as newer still. Peers then follow the folder. A device waits, rather than failing, to put a path under what its index holds as a file, since the peer that added it settles the folder that way.
- **The brake.** A folder's delete is never held for confirmation and doesn't count toward the mass-delete brake, as it removes nothing but an empty folder. A file that replaces a folder holding held deletes waits with them.
- **Peers.** A device drops a folder entry with content fields, or whose name it would read as a package. A peer's change of case in a folder's name isn't followed as a rename yet, because every path under the folder changes with it.

## Consequences

- Empty folders sync, and a folder emptied on one device stays on every device.
- Deleting a folder deletes it everywhere it's empty. On a device where it holds files that don't sync there, such as ignored ones, it stays with them, and its delete waits at each sync.
- Each folder is one more entry, toward the 1,048,576 entries a device reads.
- After the update, each device's first scan records the folders it has. Folders both devices have merge without a conflict. A folder that only one has, as one emptied by a peer before this change, reaches the other.
- A device built before this change drops folder entries as an unsupported kind and keeps removing folders a delete empties. synk/2 hasn't shipped, so no released device does.
