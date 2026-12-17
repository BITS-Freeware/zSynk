# 0027: One data folder works in a library folder at a time

Date: 2026-12-17

## Context

A data folder (`SYNK_DIR`) holds a device's indexes, journal, vault, and store. Two data folders can point at one library folder: a second `synk serve` with its own `SYNK_DIR`, a copy of a data folder, or a data folder restored from a backup beside the one still in use. Decision 0019 binds each index to its folder, so the second data folder to add the folder takes it over and the first stops at its next pass. Until then both could work there at once, and both staged changes in `.synk/staging`.

Recovery removed any staging its own journal had no open transaction for. A second data folder's journal never has the first's transactions, so it removed what the first had staged, including a file set aside partway through a delete or a package swap (the 2026-12-17 audit's E14, confirmed by a test). The vault kept a copy, but the file was gone from the library, and the first data folder could no longer put it back.

## Decision

- Each data folder stages in a folder of its own, `.synk/staging/<owner>`. The owner is 16 hex digits derived from the data folder's instance (decision 0019), so it stays the same from one run to the next, and a copy of the data folder gets another. Recovery removes only staging in its own folder that its journal has no open transaction for. It never removes another owner's staging, nor what versions before this one left in `.synk/staging` itself, unless its own journal has that transaction open; nothing else can say whether it's still needed.
- A data folder locks `.synk/lock` in the library folder while it scans, recovers, applies changes, or adds the library, and unlocks it when the operation ends. Another data folder that finds it locked stops that operation with "another zSynk is working in this folder", and tries again at its next pass. Adding a library waits the same way, so a folder can't be taken over in the middle of another data folder's work.
- The lock is held only during an operation, never while the library is idle, so it doesn't keep a drive from being ejected.
- The lock is the open file's own (`flock`), so a crash releases it. A disk that can't lock files gets a notice on the library and goes on unlocked, as before this decision.
- The lock file, like the data folder's, is never opened through a link, so a link planted in `.synk` can't turn the process ID zSynk writes there onto another file.

## Consequences

- No data folder removes what another has staged, and two can't work in one folder at once where the disk can lock.
- Staging that another data folder left, or that an earlier version left after it finished, stays in `.synk/staging` until its own data folder recovers it. It's safe to delete by hand once no other zSynk syncs the folder.
- Two data folders bound to one folder, such as a copy of a data folder started beside its original, still take turns rather than one stopping. Each sees the other's changes as edits made on this device, which costs conflict copies at worst.
- A library on a disk that can't lock files keeps the risk this decision closes elsewhere, and says so.
