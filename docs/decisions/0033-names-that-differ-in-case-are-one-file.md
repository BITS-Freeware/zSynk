# 0033: On volumes that fold case, names that differ in case are one file

Date: 2026-12-26

Amends decisions 0003, 0028, and 0030.

## Context

Decision 0028 has a Mac follow a peer's change of case in a file's name, and left a change of case in a folder's name for later, since what a Mac does with one needed a volume that folds case. Tests on such a volume found that two Macs whose names for a folder differ only in case never settled, whether one had renamed the folder or both had it before they paired:

- A file new on one Mac arrived in the folder under its name on the other. The next scan there read that as a rename and sent it back, and the Macs took turns deleting the file and making it again, at every sync, without end.
- In between, the file was missing on one of them, so it stayed missing there if the other went offline.
- A file deleted on one Mac came back from the other.
- After a change of a folder's case with an edit, the edit went around as a conflict copy, too.

One device or the vault always had the content, but no sync finished the job. In random histories of three such devices that also change the case of names, 6 of 20 never settled.

Two things caused it. A Mac wrote the peer's spelling of a path in its index while its disk kept another. And versions counted for each path on its own, so nothing said which of two spellings of one file was newer.

## Decision

- **Versions count by name.** When a scan makes a new version, its count under the device's key is one more than the highest that device knows for any path that differs from it only in case, deleted ones included. A path made by the scan also takes in the versions known for its other spellings that are deleted. So a rename to another case is a newer version of the file it renames, on any volume. A path with no other spelling counts as before.
- **The index says whether the volume folds case.** An index a device sends has `folds` set if so.
- **Two devices whose volumes both fold case compare names, not spellings.** Before reconciling, a device rewrites the peer's index in the spellings it has itself: a file here is compared with the peer's file of the same name, and a path that's only the peer's goes under the folders as they're spelled here. What differs in case alone is no difference.
- **A change of case is followed, in a folder's name as in a file's.** That takes a peer's version, under the new spelling, that is newer than the one here, and its delete record of the old spelling. A folder is renamed with one rename, with everything in it, before what's in it is. In the index, each path in the folder moves: where the peer had deleted the version here at the old path, the entry keeps its version, and the peer's is newer; anything else, such as a file the peer doesn't have yet, counts as renamed here.
- **A folder keeps its name here** when an ignore pattern matches something in it under one spelling and not under the other, or when it holds something this device can't read or keeps as an iCloud placeholder that the peer hasn't deleted. A file keeps its name if it changed since the scan. That's no longer a problem: the devices go on syncing with a spelling each.
- **A conflict copy is found by its name in any case.** One that's here under another case of its name, as when the file it's a copy of had its own changed since, is that copy. Looking for the exact name found nothing there, and then a file in the way, so the conflict waited at every sync. A new copy is newer than every delete known of its name, in any case, so a delete of an earlier copy doesn't remove it (decision 0031).
- **A peer whose volume tells case apart** is compared path by path, as decision 0003 has it, since there two spellings can be two files. If it deleted a file under another spelling than the one here, in a newer version, and holds nothing else of that name, the file here is deleted. If it holds two spellings, the one that isn't here is dropped only if its content is what the file here holds once the sync is done. It used to be compared with what the file held before, so when the peer also had a newer version of that, the old content was lost here, and then everywhere.

## Consequences

- Two Macs settle after one sync, whichever way each spells a folder. If both change the case of one name before they sync, each keeps its own.
- A device that tells case apart can hold a folder and a file, such as `F` and `f`, that are one name on a Mac. The Mac keeps the one it has and reports the other's files at each sync. Nothing is lost, and renaming either settles it.
- A crash between a folder's rename and saving the index reads as a rename made here, as for a file in decision 0028.
- `TestHistoriesWithChangesOfCaseLoseNothing` runs random histories in which people also change the case of names. CI's macOS job runs them on a volume that folds case; on Linux, on one that tells case apart.
- An index from a device built before this has no `folds`, and is compared path by path. synk/2 hasn't shipped, so no released device sends one.
