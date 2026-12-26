# 0028: A volume that folds case follows changes of case

Date: 2026-12-17

Amended by decision 0033, which follows a change of case in a folder's name too, and replaces how a rename is told and recorded.

## Context

On a peer, renaming `notes.md` to `Notes.md` is a delete of `notes.md` and a new file at `Notes.md`. On a volume that folds case, the two names are one file, and decision 0003 treated the new name as a second spelling colliding with the file here. The 2026-12-17 audit guessed this left a needless conflict copy (E16); probes found it worse:

- With an edit, the receiving Mac kept the peer's version only at a conflict name and deleted `notes.md`. The copy then spread to every device.
- Without an edit, the receiving Mac deleted the file and only got it back at the next sync, so a peer going offline in between left it missing.
- The renaming Mac, hearing from a peer that hadn't followed yet, turned the peer's old `notes.md`, a version it had itself deleted, into a conflict copy, bringing the old content back.

## Decision

- Before reconciling with a peer, a library on a volume that folds case follows the peer's changes of case. A rename is followed when the peer deleted the old name in a version as new as this device's or newer, holds exactly one live name of the same fold group, in the same folder and of the same kind, and this device holds only the old name of that group. The file takes its new name with one rename. Its index entry moves to the new name with no version of its own (or the version of a delete record this device had there), so the peer's version replaces it as any newer version does, with a vault copy. The old name becomes a delete record merging both devices' versions.
- A file that changed since the scan, or a new name that's another file, isn't renamed; the usual handling keeps both versions, as it does when the edit here is one the peer's rename hasn't seen.
- A peer's version at a name this device deleted in a newer version is old, not a second spelling: decision 0003's rewrite leaves it for reconcile to pass over.

## Consequences

- A change of case, with or without an edit, reaches a Mac as a rename: no conflict copy anywhere, and the file is never missing between syncs.
- A change of case in a folder's name, not the file's, isn't followed: each file under it is handled as decision 0003 handles any collision, as before this decision. Following it means renaming the folder for all of its files at once, which this decision leaves for later; what a Mac does with it needs checking on a volume that folds case, which the Linux tests can only imitate.
- A crash between the rename and saving the index leaves the file at its new name with no record of the rename. The next scan reads that as an edit made here, which costs one conflict copy and loses nothing.
