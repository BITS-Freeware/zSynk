# 0031: Conflict copies are files of their own

Date: 2026-12-23

## Context

When two versions conflict, the loser goes to a name made from the original's and the first 8 digits of the content's hash. The copy was recorded with the original path's version, and it was written to that name whatever the name held. Randomized histories of three devices, with people writing, moving, and deleting files between syncs, showed four ways that lost a file:

- Someone edited the copy, and the same content lost again. The copy's version came from the original path, so it seemed newer than the edit and replaced it on every device.
- Someone renamed the copy back over the original while another device edited the original. The renamed content lost again and went to the name just renamed away, and the delete of that name, in the same sync, then removed the only copy.
- A file that couldn't take a folder's place, because the folder still held files, was kept beside it over whatever had its conflict name, with no version kept in the vault.
- An original name over some 230 bytes made a conflict name longer than file systems take, so the conflict could never be settled and the file never synced again.

## Decision

A conflict copy is a file like any other from the moment it's made.

- **Its version is its own.** It counts under a key made from the content, `conflict-` and the hash's first 16 digits, on top of the versions its path has had. Every device that makes the copy makes the same version, so they agree without a conflict, and an edit or a delete of the copy is newer than it.
- **It never replaces anything.** If its name holds other content, the copy takes the next one: with 16 digits of the hash, then with all 64. If all three hold something else, both sides of the conflict stay where they are.
- **It's newer than an earlier delete of its name.** The person who deleted that copy had the content elsewhere then; now it's the losing side of a new conflict. In that sync the copy takes the place of any other change at its name.
- **Its name fits.** The original's name is cut, between characters, so that the whole stays within 255 bytes with the extension kept.

Both devices work this out from the same two indexes, so they put the copy in the same place in the same version.

A change that would replace or delete a version it doesn't cover, because something earlier in the same sync put it there, waits for the next sync.

## Consequences

- A copy someone deleted stays deleted, and one they edited stays theirs.
- The same content losing twice can leave two copies when the first was edited. That's one file more, not one fewer.
- A vector can hold `conflict-` keys. They count toward the 256 keys a device reads per vector, one for each different content that lost at a path and was then edited or deleted there.
- `TestHistoriesLoseNothing` replays the histories that found these on every run of the tests, and others on demand.
