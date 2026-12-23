# 0024: Packages keep their empty folders and links

Date: 2026-12-17

## Context

A package (a Keynote file, a Scrivener project, a text bundle) is synced as one unit: its manifest lists its files, and a device applies it only once every file verifies (README rule 3). The manifest listed only regular files, so the folders a package held that were empty, and its symbolic links, never reached another device, and the vault's copy of a package dropped its links too. A Scrivener project's empty `Snapshots` folder, a text bundle's empty `assets`, or an empty Ulysses group arrived missing, and a version put back from the vault was a different package from the one that was kept.

A link is a risk a file isn't. One a peer sends could point anywhere, and apps that open the package follow it.

## Decision

A manifest also lists a package's empty folders (`dirs`) and its links (`links`, each a path and a target). A folder that holds anything else in the manifest comes with it and isn't listed. Both lists are left out when empty, so a package without either has the manifest, and the hash, it had before.

A link's target must be relative and name no `.` or `..` step. Such a link, and any link it leads through, stays in the folder that holds it, so none can reach outside the package. A package holding a link that breaks that rule isn't captured: the scan reports it and keeps what the index knows, instead of syncing the package without the link. A manifest from a peer is refused if a link breaks the rule, or if anything is listed inside a file, a link, or a folder it says is empty. Applying makes the folders and then the links, last, so nothing is written through a link.

The vault copies a package's links that keep the rule and its empty folders, and reading an encrypted copy gives both back. Versions kept before this change carry the hash of the manifest without them, so restoring accepts that hash too when the copy has them.

## Consequences

- Packages arrive and come back from the vault whole, links and empty folders included.
- A package with a link that leads out of it stops syncing, with an error saying so. It was syncing torn before.
- After the update, a package with empty folders or links reads as changed once, so it syncs as a new version. The scan's cache tags a package's entry with the manifest's format, so a cached hash from before isn't reused.
- A device built before this change ignores the two lists, and drops what they hold, as before.
