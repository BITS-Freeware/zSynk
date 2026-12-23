# Threat model

zSynk assumes the user's documents are more valuable than convenience. The engine is biased toward extra copies, not extra deletes.

This document says who can attack a zSynk device, what they can try, and what stops them. It follows the code: every claim here is one a test or the code itself backs. Where a limit remains, it says so.

## Assets

- Live library files (Obsidian vaults, iWork packages, Ulysses sheets).
- The version vault (previous versions of every overwrite/delete).
- Device identity keys.
- Pairing sessions (offers, codes, tokens).

## Trust boundaries

A zSynk device trusts, in decreasing order:

1. **The user's own account.** Anything running as the user can read the data folder, the API token in it, and the keys. This is the base trust; zSynk can't defend against it (see "Other local users").
2. **Paired devices.** After a pairing exchange, a device holds the other's public key and syncs the libraries shared with it.
3. **The local network.** Unpaired devices on the same network can connect to the peer port but prove nothing, and get refused. zSynk doesn't announce itself there ([decision 0032](decisions/0032-devices-pair-by-link-and-stay-quiet.md)).
4. **Everything else**, including the internet: the peer port refuses addresses it doesn't consider local unless `allowInternetPeers` is set, and the API listens on loopback only.

## Adversaries and faults

### A web page in a browser

A page runs in a browser on the same Mac and wants to drive the local API at `127.0.0.1:7421`: enable a library pointing anywhere, start a pairing that trusts the attacker's device, or read the status.

What stops it, in `internal/api/server.go` (`guard`):

- The API requires a bearer token, created at startup and kept with mode 0600 in the data folder. A page can't read it, and a "simple" cross-origin POST can't carry an `Authorization` header.
- Requests whose `Host` header isn't `127.0.0.1:<port>` or `localhost:<port>` are refused, so DNS rebinding can't point a browser at the API and read replies.
- Any request carrying an `Origin` header is refused. Browsers attach one to every cross-origin request, and to preflights, so a page can neither send a JSON POST nor read a response.
- POST bodies must be `application/json`; a form or `text/plain` POST is refused before the body is decoded.
- Every route is registered with its method; a `GET` can't reach a handler that changes anything.
- The socket listens on loopback only; `Listen` refuses anything else.

What remains: a page can always ask `/v1/health`, which answers only whether the daemon is up, with no data. A browser extension or a page the user has granted localhost access to is still stopped by the token.

### Another local user, or another app on the same Mac

MacOS accounts other than the user's, and sandboxed apps with network access, can reach loopback ports.

- **The API:** the token file is mode 0600 in the user's data folder, and `LoadOrCreateToken` replaces a token file other users could read. Another user knows none of the hosts, codes, or tokens, so every API answer is 401.
- **The peer port:** connecting is possible, but a session needs a key the daemon has paired with. An unpaired connection gets one pre-authentication message, at most 64 KiB, in 10 seconds, and then a refusal. Concurrent unauthenticated connections are capped (64 in all, 8 per host), so they can't exhaust memory.
- **The files:** library files and the data folder carry the user's own permissions. What another user can do to them is what macOS already allows, and zSynk neither widens nor narrows that. zSynk never opens its lock files, in the data folder and in a library's `.synk` folder, through a link, so a link put there can't make it write to another file.

What remains: malware running **as the user** can do anything zSynk can — read the token, read the libraries, run the CLI. zSynk doesn't try to contain a compromised user account; no user-level program can.

### An attacker on the network path

Someone on the same Wi-Fi, or any router between two paired devices, can read, record, alter, replay, or replace traffic, and can try to sit in the middle of a pairing.

What stops it, in `internal/transport` and `internal/engine/session.go`:

- **Confidentiality and integrity.** Every connection is TLS 1.3 with the ALPN protocol `synk/2`, and session tickets are off, so nothing is carried over an old session. Each end presents its device's Ed25519 key in a self-signed certificate, and each end refuses any other key. All bytes, including indexes, want lists, blobs, and pairing tokens, are inside that channel.
- **Impersonation.** A sync connection is accepted only from a key already on the paired list; pairing connections are accepted only with a valid proof (below). A device ID shown in the UI is derived from the key, so a connection's identity is the key itself, matched by the whole key, not by the readable ID.
- **Replay and relay of pairing proofs.** Each side proves it knows the offer's code and token with an HMAC that covers the TLS exporter binding of that one connection (`docs/PROTOCOL.md`). A device in the middle holds two different TLS sessions, so a proof captured on one can't be replayed on the other.
- **Man in the middle of a pairing.** The offer link (`synk://pair?…`) carries the offering device's full key fingerprint, and the joining device refuses any other key. Typed pairings have no fingerprint to pin, so there the proofs carry the binding, which keeps a middle out as long as the token stays secret; `PROTOCOL.md` says when each applies.
- **Tampering with content.** Content is addressed by SHA-256 everywhere: a peer can only send bytes whose hash the receiving device asked for and verified. Bytes that don't match go to quarantine, never into a library.
- **Framing attacks.** Pre-authentication frames are capped at 64 KiB, bodies at limits set by the index that names them, and every allocation the peer can influence is bounded before the peer is trusted.

What remains: an attacker on the path can always refuse service (drop or stall connections). A device that paired by typing a code is safe against a middle only while the token stays secret; if the user reads the token out loud on an untrusted channel, that pairing is between the user and whoever holds it.

### A compromised paired device

A device the user legitimately paired with, whose software later turns hostile, or is stolen. This is the strongest adversary inside zSynk's boundary, and the one the October 2026 assessment was most worried about.

What stops it:

- **Confinement.** Paths that arrive from a peer are validated (`safepath.Check`) and every file operation goes through an `os.Root` opened on the receiving library. A peer cannot name a path outside that library, inside `.synk`, or through a symlink; writes land in the library or nowhere. The links a package holds are made as links, after everything else in it, and only with relative targets that name no `.` or `..` step, so a link a peer sends leads nowhere outside its package ([decision 0024](decisions/0024-packages-keep-their-folders-and-links.md)).
- **Least content.** A device serves only content its own index referenced, and only to a device the library is shared with (`ShareWith` is enforced on both sides). A peer cannot pull another library's bytes. Sharing with every paired device is a setting of its own, so unpairing a library's last listed device leaves it shared with no device rather than with all of them ([decision 0020](decisions/0020-sharing-with-every-device-is-explicit.md)), and a new library syncs with no device until the user picks some ([decision 0026](decisions/0026-a-new-library-syncs-with-the-devices-you-pick.md)).
- **Bounded damage per connection.** Wants are limited to blobs the received index needs; unsolicited blobs end the session; sizes are bounded by the index; received bytes are hash-verified before storage.
- **The vault.** Every overwrite and delete takes a vault snapshot first, and a snapshot failure aborts the change (rule 4). No limit removes a file's last copy, so even a peer that deletes everything shared with it leaves the previous bytes in the receiving device's vault, restorable with `synk restore`, until the user clears them ([decision 0021](decisions/0021-the-vault-keeps-last-copies-and-holds-incoming-mass-deletes.md)).
- **The brake, on both sides.** A delete a peer sends is braked as the receiving device's own scan's are: more than 50 files, or more than a tenth of a library, losing their content at once are held until the user confirms or restores them there. Confirmed, their vault copies are held beyond every limit until the user releases them.

What remains, said plainly:

- A compromised paired device can **change or delete anything in the libraries it is shared with**, on every device that shares them. Pairing is the trust boundary; this is inherent to sync. The vault makes it recoverable, not preventable. Deleting below the brake, a few files at a time, gets past it; overwriting a file again and again pushes its older versions past the vault's count and age limits. Each file's last copy stays all the same, and raising the limits, or setting them to 0, keeps more.
- It can exhaust disk or connections within the limits above, which shows up as failed syncs, not lost data.
- It can send an index claiming counts under this device's replica key that this device never made. This device then reads its own index as rolled back and starts a new replica key ([decision 0019](decisions/0019-an-index-is-bound-to-its-folder-and-data-folder.md)). That costs conflict copies, which keep both versions, and one session that ends with an error; nothing is replaced or deleted because of it.

### The relay operator

Whoever runs the relay that a pair falls back to (a `synk-relay` the user runs, the Cloudflare Worker, or anything on the path to either) carries every relayed byte.

What stops it, in `relay/` and `internal/engine` ([decisions 0012](decisions/0012-relay-secret-derives-from-peer-keys.md) and [0013](decisions/0013-relay-room-includes-the-library.md)):

- **Only ciphertext crosses it.** The relay splices two WebSocket connections, and the peers run the same pinned TLS 1.3 session they run on the LAN inside that WebSocket stream. A `wss://` relay terminates only the outer TLS of each WebSocket; the peers' own session is end to end inside it. The relay can't read, change, or inject anything, and it can't pass as either device.
- **It is never a peer.** A device dials the relay only after every direct address has failed, and never records the relay as a peer's address (`TestSyncFallsBackToRelay`).
- **One room per library.** The room name folds in the library's ID, so two libraries of one pair never share a room (`TestTwoLibrariesOfAPairUseSeparateRooms`).
- **A room serves its pair only.** The device answering in a room takes no pairing there, even with the offer's code and token, and serves no other paired device (`TestARelayAnswerTakesNoPairing`, `TestARelayAnswerServesOnlyItsRoomsDevice`).

What remains: the relay sees room names, which pairs are active and when, and the sizes and timing of their traffic, and the Worker's request logs keep the room names. A room name derives from the two devices' public keys, so anyone holding both keys can compute it and take a slot, and a hostile relay can refuse or stall any rendezvous. `synk-relay` limits what one client can hold: a request has 10 seconds to send its headers, a room closes after 5 minutes with no traffic either way, and it holds at most 1,024 rooms at once (`-max-rooms` and `-idle` change the last two). The memory a connection takes follows what it has sent, not the length a frame claims, up to one frame, and two more while a device waits for the other. Someone on the internet can still fill the rooms: relayed sync stops until theirs close, and nothing is exposed.

### A stolen device or disk image

A laptop that is stolen, a disk image taken from a backup, or a process that reads the data directory, all get the store at rest: the vault (kept versions, quarantined bytes) and the blob store (live content).

What stops it, in `internal/vault` and `internal/blob` ([decision 0016](decisions/0016-vault-and-blob-stores-are-encrypted-at-rest.md)):

- **Encryption at rest.** When the user has turned encryption on (`synk encrypt`, or Settings in the Mac app), every vault and blob file is an AES-256-GCM envelope under a key derived from a passphrase with Argon2id. The data folder never holds the passphrase; a check file verifies it before reads. A stolen disk yields ciphertext and a salt, and recovering the data needs the passphrase.
- **The passphrase stays out of sight.** The Mac app keeps it in the login keychain and hands it to the daemon on a pipe, never in the environment or the arguments, where other programs can read it ([decision 0029](decisions/0029-the-mac-app-keeps-the-passphrase-in-the-keychain.md)). A daemon given a passphrase refuses a store that isn't encrypted, so deleting the check file can't quietly turn encryption off.
- **No plaintext side channels.** In an encrypted vault, quarantined content is stored under a fixed label, so file names do not appear on disk.

What remains: the protection is opt-in. Until `synk encrypt` runs, the store is plain text and a stolen disk is a full read. Even with it, a file on its way in is plain text on disk until it's stored: content arriving from a peer is staged under `blobs/partial` and sealed when the transfer finishes, and a sealed store drops what an interrupted transfer staged when it opens, so a sealed store can't resume a transfer across a restart. A disk taken mid-transfer, or after a crash before the next start, can hold that plaintext. And the passphrase is the single point of failure: losing it loses the local version history and content (the other devices still hold their copies), and a passphrase that is also the user's password is only as strong as that password. With the Mac app, the passphrase is as safe as the login keychain: anyone signed in as the user can read it, so encryption at rest protects a disk or a backup taken away from the Mac, not the Mac in use.

## Out of scope (for now)

- A compromised user account (malware running as the user). See "Other local users".
- Encrypting the library folders themselves. They are the user's own files, which their apps read and write, so they stay plain files; encryption at rest covers the vault and the blob store only (above).
- Multi-user sharing. zSynk is for one person's machines.
- Real-time collaborative editing inside a single document.
- Traffic analysis: sizes and timings of syncs are visible to anything on the path, encrypted or not.

## Recovery

`synk doctor` reports missing folders, unpaired state, and placeholder hits. The vault under `$SYNK_DIR/vault/versions` holds previous snapshots. Restoring is `synk versions` and `synk restore`; we never "heal" by deleting extras.
