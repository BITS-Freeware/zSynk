# App presets

zSynk hides folder hunting. Each preset knows where the app usually keeps files, which paths are packages, and what must never be treated as user data.

| Preset | Default posture | Notes |
| --- | --- | --- |
| Obsidian | User-picked vault | iCloud Drive vaults are refused; move the vault to a local folder first. Read-only on iOS in `Files → zSynk → Obsidian`. |
| iA Writer | In-place local library | `.textbundle` is atomic. Read-only on iOS in `Files → zSynk → iA Writer`. |
| Ulysses (On My Mac) | In-place local library | iCloud Ulysses is unsupported. External Folders are preferred. |
| Pages / Keynote / Numbers | Managed `~/Documents/Synk/…` | Never the iCloud container. Packages swapped as a whole. |
| Logseq, Zettlr, Typora | External folder | Pick the graph/workspace. |
| Scrivener | Managed folder | `.scriv` is a package; close the project for first sync. |
| Drafts | Managed folder | Drafts’ database is not a folder; point an action at zSynk. |
| Any folder | User-picked | Packages still detected by extension. |

## iCloud

A folder in iCloud Drive, or in another cloud storage folder, is refused: zSynk won't sync it in place, and says to move it to a local folder and pick that. zSynk doesn't move it for you. Syncing *through* iCloud is the bug we are replacing: placeholders, eviction, and package tearing.

## iPhone and iPad

In 0.1.0 the phone is read-only. The iOS app keeps each library in its own folder, and Files shows them under zSynk, where apps can open the files to read them. Edits made on the phone don't sync back: the File Provider refuses writes, and no other app can reach the folders themselves ([decision 0011](decisions/0011-file-provider-is-a-read-only-view.md)). Editing on the phone comes later.

## Adding a preset

Add an entry to `internal/apps/catalog.go`. Keep ignore lists conservative (caches, workspaces that fight, trash). When in doubt, sync the file — extras are safer than missing notes.
