# Architecture

zSynk is a local-first, paired-device sync system. There is no required cloud account. A device is trusted only after an explicit pairing code/QR exchange.

```
┌──────────────────────────────────────────────┐
│  Mac menu bar / iOS app                      │
│  install → name device → pick apps → pair   │
└──────────────────┬───────────────────────────┘
                   │ localhost HTTP (loopback only)
┌──────────────────▼───────────────────────────┐
│  synk daemon                                 │
│  presets · pairing · doctor                  │
└──────┬───────────────┬──────────────────────┘
       │                 │
       ▼                 ▼
  safety vault      sync engine
  (versions,        (scan → version vectors
   quarantine,       → reconcile → apply)
   journal)
```

## Data path

1. **Scan** the library. Packages are one entry, and every other folder is an entry of its own, so empty folders sync ([decision 0030](decisions/0030-folders-sync-as-paths-of-their-own.md)). `.icloud` files are incomplete, never tombstones. Ignore lists hide caches, not user notes.
2. **Advance** the folder index. A tombstone is created only if a path was live in the last committed index and is confirmed gone. The index is used only on the folder its `.synk` marker binds it to, and only by the data folder that wrote it; otherwise the library stops, or starts a new history under a new replica key, so a missing folder never reads as deletes and a counter is never used twice ([decision 0019](decisions/0019-an-index-is-bound-to-its-folder-and-data-folder.md)).
3. **Reconcile** with a peer’s index using version vectors, not clocks.
   - Remote dominates → take remote.
   - Local dominates → keep local.
   - Concurrent edits → deterministic winner at the original path plus a `.synk-conflict-<hash>` copy so both versions survive on both devices. The copy is a file of its own and never replaces another ([decision 0031](decisions/0031-conflict-copies-are-files-of-their-own.md)).
   - Concurrent delete vs edit → **the edit wins**.
   - A folder is removed only once it's empty, and wins over a file at its path, since what it holds is named under it.
   - Too many deletes at once, from a scan here or from a peer → held until the user confirms or restores them ([decision 0021](decisions/0021-the-vault-keeps-last-copies-and-holds-incoming-mass-deletes.md)).
4. **Fetch blobs** by SHA-256. Bytes that do not hash as claimed go to quarantine and are not written.
5. **Apply** through a journal: start → snapshot old bytes → prepare staging → fsync → rename → commit. A crash during prepare rolls back; a crash after prepare finishes the rename. The new content and the file it replaces trade places in one step, and what came out is checked against the snapshot: a save that landed at that moment goes back, and the path waits for the next scan. On a file system that can't exchange two paths, a file is replaced by a plain rename, which such a save doesn't survive. Each data folder stages in its own folder in the library's `.synk/staging`, and locks the library folder while it works there, so two data folders pointed at one folder never undo each other's work ([decision 0027](decisions/0027-one-data-folder-works-in-a-library-folder-at-a-time.md)). The vault's limits are the user's to set, and no limit removes a file's last copy.

## Packages

A `.pages` / `.key` / `.numbers` / `.textbundle` / `.scriv` directory is hashed by a canonical manifest of interior files. Materialization writes a complete staging tree, verifies the manifest, then swaps the directory. The host app never sees a half-written bundle.

## Pairing

Each device has an Ed25519 identity. The device ID is a Crockford-base32 fingerprint of the public key. Pairing exchanges names and public keys after a short code plus a high-entropy token (the QR carries the token; typing the code alone is not enough on a hostile LAN). `synk pair-offer` arms an offer for an hour, through the daemon's API while one runs, or in `$SYNK_DIR/pairing.json` for the next `synk serve` to accept. Every connection is TLS 1.3 with each device's whole public key pinned by the other, so everything in a session comes from the paired device; frames carry no signatures of their own ([PROTOCOL.md](PROTOCOL.md)).

The joiner advertises its listen *port*; the acceptor stores `remoteIP:listenPort`, not the ephemeral TCP source port.

## Relays

LAN is TCP on port 7420. When NAT would block a path, devices can use an optional dumb relay that splices already-encrypted frames (see `relay/`). The relay cannot read file bytes. If a future build uses Syncthing’s relay network, this component can be skipped.

## The local API, and what the apps see

One process at a time holds the data folder, under a lock in `SYNK_DIR`. The daemon holds it while it runs; every `synk` command tries the folder first and, while a daemon is running, goes through the daemon's local API instead — loopback only, bearer-token authenticated, hostile to browsers. The apps on the device use the same API: `GET /v1/status` reports every library's state with the reason anything is stuck, and `GET /v1/events` streams what happens as it happens (a sync that failed and why, deletes held for confirmation, a device that paired or unpaired, a library paused, resumed, or removed), as server-sent events. A reader that falls behind loses events rather than slowing the daemon; what happened is still in `synk.log` and in status.

`synk pause` and `synk resume` stop and restart a library's syncing without touching its files. `synk remove` stops syncing a library and keeps everything — the files, the versions in the vault, and the index — so enabling the same folder again picks up where it left off. Enabling the library on another folder starts a new history instead, and deletes nothing. `synk unpair` forgets a paired device: the libraries stop sharing with it and its connections are refused. None of these delete user data. A library syncs only with the devices the user picks for it, on each device; a new one syncs with none until then ([decision 0026](decisions/0026-a-new-library-syncs-with-the-devices-you-pick.md)).

## iOS

iOS cannot run a full daemon in the background. The companion app:

- Runs the same engine while foregrounded and during granted background tasks.
- Keeps each library in its own folder in the app group container's Documents, one per app. A read-only File Provider extension shows those folders in Files, so Obsidian, iA Writer, Pages, and Keynote can open the files there ([decision 0011](decisions/0011-file-provider-is-a-read-only-view.md)). A build without the app group entitlement falls back to the app's own Documents folder, which Files shows as **On My iPhone → zSynk** ([decision 0010](decisions/0010-ios-libraries-live-in-the-app-sandbox.md)).
- Treats a Mac (or any always-on paired device) as the usual catch-up peer. Two iPhones with no Mac in the middle will sync when both apps are open.

That is honest. “Continuous iOS sync while the phone is in a pocket” is an Apple limitation, not a configuration problem.

## What the user sees

1. Name this Mac.
2. Tap the apps to keep in sync.
3. Scan a QR on the other device.
4. Green status. Conflicts, if any, are extra files with obvious names — nothing is silently chosen.
