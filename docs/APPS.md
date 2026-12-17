# App presets

zSynk hides folder hunting. Each preset knows where the app usually keeps files, which paths are packages, and what must never be treated as user data.

| Preset | Default posture | Notes |
| --- | --- | --- |
| Obsidian | User-picked vault | iCloud Drive vaults are refused; move the vault to a local folder first. Read-only on iOS in `Files → zSynk → Obsidian`. |
| iA Writer | In-place local library | `.textbundle` is atomic. Read-only on iOS in `Files → zSynk → iA Writer`. |
| Ulysses (On My Mac) | In-place local library | iCloud Ulysses is unsupported. External Folders are preferred. |
| Pages / Keynote / Numbers | Managed `~/zSynk/…` | Never the iCloud container. Packages swapped as a whole. Libraries made earlier keep `~/Documents/Synk/…`. |
| Logseq, Zettlr, Typora | External folder | Pick the graph/workspace. |
| Scrivener | Managed folder | `.scriv` is a package; close the project for first sync. |
| Drafts | Managed folder | Drafts’ database is not a folder; point an action at zSynk. |
| Any folder | User-picked | Packages still detected by extension. |

A library syncs only with the devices you pick for it, on each device: on the Mac from the library's "Syncs with" menu or the device's menu under Devices, and on the phone from the library's page. A new library, and a newly paired device, sync nothing until you pick.

## iCloud

Managed libraries live in `~/zSynk`, outside Documents and Desktop. When iCloud's Desktop & Documents Folders option is on, everything in those two folders is in iCloud Drive, and zSynk can't tell yet, so it can't refuse them: keep libraries you pick yourself outside Documents and Desktop if that option is on.

A folder in iCloud Drive, or in another cloud storage folder, is refused: zSynk won't sync it in place, and says to move it to a local folder and pick that. zSynk doesn't move it for you. Syncing *through* iCloud is the bug we are replacing: placeholders, eviction, and package tearing.

## Drives and shares inside a library

A library syncs the volume its folder is on. A drive, disk image, or network share mounted at a folder inside a library is left out: the scan lists it as skipped, and zSynk neither writes nor removes anything in it. When it unmounts, the empty folder it leaves doesn't read as deleting what it held. To sync what's on it, add it as a library of its own.

## iPhone and iPad

In 0.1.0 the phone is read-only. The iOS app keeps each library in its own folder, and Files shows them under zSynk, where apps can open the files to read them. Edits made on the phone don't sync back: the File Provider refuses writes, and no other app can reach the folders themselves ([decision 0011](decisions/0011-file-provider-is-a-read-only-view.md)). Editing on the phone comes later.

The app does reach the engine's safety controls ([decision 0023](decisions/0023-the-phone-reaches-the-safety-controls.md)). A library's page shows the deletes it holds, with a choice to keep the files or delete them, and its history, where any version can be put back; the copies mass deletes left can be released there. Paired devices can be unpaired with a swipe, and Settings has the device's name, the relay, and how much history to keep. Encryption at rest is a Mac setting: on the phone, iOS's data protection encrypts the app's files with a key tied to the passcode, and by default they can be read once the phone has been unlocked after a restart.

## Adding a preset

Add an entry to `internal/apps/catalog.go`. Keep ignore lists conservative (caches, workspaces that fight, trash). When in doubt, sync the file — extras are safer than missing notes.
