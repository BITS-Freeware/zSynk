# 0022: The display name is zSynk

Date: 2026-12-17

## Context

The project is published as zSynk (decision 0018 moved the Apple identifiers to `com.bristleconeit.zsynk`), but the apps, the README, and the docs still called it Synk. A name the user sees in one place and not another makes it harder to tell which app holds their documents. Much of the code also says Synk in names no user sees: Go packages and types, Swift types and the module, the `synk` command, `SYNK_*` variables, the `.synk` marker folder, `synk://` pairing links, the `X-Synk` header, and the Bonjour service type. Some of the name is on disk: the data folder (`Application Support/Synk` on the Mac and the iPhone) and the managed `~/Documents/Synk/<App>` folders that the iWork, Scrivener, and Drafts presets use.

## Decision

Everything a user reads says zSynk: the Mac and iPhone apps' names, the File Provider's location and messages in Files, the apps' titles and messages, the CLI's help and messages, the presets' hints and warnings, the issue templates, the README, and the docs. The Mac app is built as `zSynk.app`.

These keep the name Synk:

- The `synk` command and `synk-relay`, and `SYNK_*` environment variables.
- Code names: Go packages and types, Swift types, the Xcode project, targets, and schemes, and the Swift module (`@testable import Synk`).
- Anything another device or an older build reads: the `.synk` marker, `synk://` links, the `X-Synk` header, the `_synk._tcp.` Bonjour type, and the advertised Bonjour names.
- Folders on disk: the data folder and the managed `~/Documents/Synk/<App>` folders. Renaming them would move or orphan a user's identity, keys, vault, and libraries for a name only Finder shows.
- Dated history: decision records, the October 2026 assessment, and earlier STATUS log lines.

## Consequences

- An install from before the rename keeps its data folder and libraries; only the names on screen change.
- On the iPhone, Files shows the libraries under zSynk, so the presets' hints and the docs say Files → zSynk.
- A new managed library still goes in `~/Documents/Synk/<App>`, so Finder shows a Synk folder. Moving the default to `~/Documents/zSynk` would need a migration that moves existing managed folders without breaking a library's binding (decision 0019), and is left for later.
