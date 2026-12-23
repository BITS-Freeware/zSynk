# 0019: An index is bound to its folder and its data folder

Date: 2026-12-17

## Context

A library's index records the version of every path the device has seen,
and its version vectors decide which version is newer. Both rest on two
assumptions the code never checked:

- The index describes the folder it's scanned against. A path the index
  knows and the folder lacks is read as a delete and sent to every peer.
- A device's counters never go back. A counter used twice names two
  versions, and the older one can then win over an edit made later,
  with only a vault copy left.

The 2026-12-17 audit showed both breaking. Removing a library and adding
its ID on another folder read every file the old folder had and the new
one lacked as deleted, because the kept index was reloaded at start and
the old marker check accepted any folder holding one known file (finding
E1). Removing and adding a library without a restart started it over with
an empty index under the same device ID, so a peer's older version beat
the newer local edit (E2). An index that's lost, damaged, restored from a
backup, or copied with the data folder does the same (E2 and E3), and a
damaged index or journal stopped the daemon from starting at all (E11).

## Decision

Each index is kept with a binding that only this device reads; peers get
the index exactly as before, so the wire format is unchanged.

- **Replica key.** A device counts its versions under a key of its own
  per index, `<device ID>.<8 hex digits>`, rather than its device ID. A
  version still records the device that made it (`by`). Every new index
  gets a new key, and so does an index that may be behind what the
  device already counted: one written before this decision, or one that
  another data folder wrote. Counts under the old key stay in the
  vectors, so nothing already synced changes, but the old key is never
  counted under again.
- **Root ID.** Each library folder's `.synk` marker holds a random root
  ID, and the binding holds the same ID. A scan runs only on a folder
  whose marker holds the binding's ID; a missing marker or another ID
  stops the library with a "folder is missing" error, never a delete.
  Only a library with no files on this device gets a missing marker back,
  because no scan of it can delete anything.
- **Instance.** The data folder holds an `instance` file with a random
  ID. The binding records that ID with the file's inode number and inode
  change time. A restore or a copy recreates the file, so an index read
  by a data folder that isn't the one that wrote it gets a new replica key
  before it counts anything.
- **New history.** Adding a library whose kept index describes another
  folder, or whose index is missing or damaged, starts a new history: a
  new replica key, a new root ID written to the marker, and an empty
  index. Its first scan records every file as new, so nothing reads as
  deleted, and the other devices merge the folder with theirs: equal
  files stay as they are, and a file that differs is kept both ways as a
  conflict copy. The old index file is kept aside, as
  `<id>.json.retired-<time>` or `<id>.json.damaged-<time>`.
- **Resume.** Adding a library whose kept index describes the same folder
  resumes that index, with or without a restart. Updating a library that
  is already added never rebinds it.
- **Rollback a peer reveals.** A rollback the data folder can't see, such
  as a disk image put back in place, shows when a peer holds a version
  counted under this device's current key at a higher count than the
  index records for that path. The device then moves to a new key, and
  every version it made that the index holds trades its count under the
  old key for a first count under the new one. Such a version still
  supersedes what it was made from, but it's concurrent with every
  version this device hasn't seen, so each is kept as a conflict copy
  rather than replacing the other, and a delete from here can't remove a
  version this device never had. The session or pull that finds it stops
  with `ErrRolledBack` before anything is applied on either side, and the
  next one runs on the new key. Paths are compared within their
  case-folded group, and conflict copies are skipped, because both carry
  vectors that came from another path.
- **Damaged files.** A damaged index is set aside and its library starts
  a new history. A damaged journal keeps its readable records and a copy
  of the file as it was; recovery leaves staging it can't account for in
  place, and each library holds every delete its next scan finds until
  the user confirms or restores them, across restarts (`holds.json`). The
  library's status carries a notice saying what happened.

## Consequences

- E1, E2, and E3 can no longer lose a newer version or send a delete,
  and E11 no longer stops the daemon. Two data folders pointed at one
  library folder no longer both sync it: the second binds the folder,
  and the first stops with a "folder is missing" error before it
  recovers, scans, or applies anything there. That narrows E14 but
  doesn't close it: the second still removes staging the first left
  behind when it recovers. (Decision 0027 closes it: each data folder
  stages in its own folder, and only one works in a folder at a time.)
- A new history after a lost index or a rollback costs conflict copies:
  every file this device last changed that another device has changed
  since, or that differs from another device's copy, is kept both ways.
  That's the price of never guessing which side is newer.
- Libraries added before this decision adopt a binding at their next
  start: a new replica key and a root ID written to their marker. A kept
  index of a removed library from before this decision can't be
  verified, so adding that library again starts a new history.
- A library whose marker is gone, or whose folder was replaced, must be
  removed and added again to sync; the error says so.
- A path's vector gains a key each time this device changes it after a
  new history, a rollback, or a start on which the instance file's
  identity changed (a restore, a copy, or anything else that changes the
  file's inode change time, such as a chmod). A peer reads at most 256
  keys per vector and drops an entry with more, which stops that path
  syncing but deletes nothing. Those events are rare, and nothing in
  Synk changes the instance file once it exists.
- What is still undetectable: a rollback in place (same inode and change
  time on the instance file) after which this device counted past every
  version it lost before any peer showed it one. The vault still holds
  the overwritten bytes.
- A compromised paired device can claim this device lost versions, which
  costs conflict copies and nothing else.
- Pruning tombstones later must keep this check in mind: an entry this
  device dropped would read as a lost version when a peer still holds it.
