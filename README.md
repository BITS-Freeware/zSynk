# zSynk

**Keep writing, not wiring.**

zSynk is a document sync system for people who want Obsidian, Ulysses, iA Writer, Keynote, Pages, and Numbers on every Mac and iOS device they own — without iCloud, without rsync recipes, and without a computer-science hobby.

Install. Name this device. Click the apps to keep in sync. Scan the other device. That is the whole configuration.

## Why this exists

Apple’s sync is proprietary, opaque, and hostile to the documents it claims to protect. iWork files are packages; iCloud placeholders look like files; a “delete on one machine” can evaporate a vault before anyone notices. Technical users survive with Syncthing. Everyone else lives with drift, duplicates, and dread.

zSynk is the product in the middle: Syncthing-grade caution, none of the control panel.

## What it does

- **App-aware.** Presets for Obsidian, Ulysses (local library), iA Writer, Keynote, Pages, Numbers, Logseq, Scrivener, and any folder you point at.
- **Package-safe.** `.pages`, `.key`, `.numbers`, `.textbundle`, `.scriv` are copied as one unit. Interior files are never applied independently.
- **Paranoid.** Version vectors, not clocks. Every overwrite is snapshotted. Concurrent edits keep **both** versions. Concurrent deletes lose to edits. iCloud placeholders are never treated as deletes. Bytes that do not match their hash go to quarantine.
- **Paired, not public.** Devices trust each other only after a code/QR exchange. There is no required account.
- **Honest about iOS.** The companion app syncs while it is open (and during the background time iOS actually grants). On the phone a library is read-only for now: open it from Files → zSynk to read it, but edits made on the phone don't sync back ([decision 0011](docs/decisions/0011-file-provider-is-a-read-only-view.md)). A Mac on the same pair is the usual always-on peer.

## License note (Syncthing)

Syncthing is MPL-2.0. That license **does** allow wrapping it in a larger application so long as Syncthing files stay MPL and their source remains available.

The engine in this repository is original (Apache-2.0) because iWork packages, iOS File Provider, and iCloud placeholders need a safety layer Syncthing does not provide. Syncthing can still be an optional bulk transport later; see [docs/LICENSE_AND_SYNCTHING.md](docs/LICENSE_AND_SYNCTHING.md).

## Status

zSynk is pre-release. The engine passes its test suite, including reproductions of every critical finding in the [October 2026 assessment](docs/ASSESSMENT.md), but it hasn't been tested on real hardware with real libraries yet. Don't point it at documents you can't afford to lose, and keep your own backups.

| Piece | State |
| --- | --- |
| Sync engine, vault, journal, reconcile | Tested; assessment safety fixes landed |
| Pairing and peer transport | Tested: mutual TLS 1.3 with pinned Ed25519 keys ([protocol](docs/PROTOCOL.md)) |
| App catalog and discovery | Present |
| Folder watch and peer catch-up | Present |
| Folders | Present: empty folders sync, and a device removes a folder only once it's empty ([decision 0030](docs/decisions/0030-folders-sync-as-paths-of-their-own.md)) |
| `synk` CLI and loopback API | Present; the API needs a bearer token and rejects browsers |
| Kept versions and restore | Present (`synk versions`, `synk restore`, and each library's History in the Mac app) |
| macOS SwiftUI app | Built and tested in CI against two real daemons; release signing machinery ready. Screens for history and restore, unpairing, the relay, ignore patterns, history limits, and encryption are new and not yet checked on a Mac |
| iOS SwiftUI app | Builds for the simulator with the engine embedded; pairing, libraries, camera QR pairing and the read-only File Provider extension tested there |
| Optional NAT relay | Self-hostable `synk-relay` binary with a Go client in the daemon (`synk relay wss://HOST` sets it); a Cloudflare Worker in `relay/worker` is the optional hosted convenience |
| Selective sync | Present: per-device ignore patterns per library (`synk ignore`), never propagated as deletions ([decision 0015](docs/decisions/0015-selective-sync-is-per-device-ignore-patterns.md)) |
| Encryption at rest | Present: the vault and the blob store seal under a passphrase (`synk encrypt`, or Settings in the Mac app, which keeps it in the keychain); a stolen disk yields ciphertext for those two stores, while the library folders stay plain files for their apps to open ([decision 0016](docs/decisions/0016-vault-and-blob-stores-are-encrypted-at-rest.md)) |
| iOS background sync | Best effort: a flush when the app is backgrounded, then BGTaskScheduler refresh/processing tasks at the system's discretion; no push notifications, which would require a service of ours ([decision 0014](docs/decisions/0014-ios-background-sync-is-opportunistic.md)) |

What comes next is in [ROADMAP.md](ROADMAP.md), and where the work stands is in [STATUS.md](STATUS.md).

## Quick start (engine)

The command-line tool is `synk`.

```bash
git clone https://github.com/BITS-Freeware/zSynk
cd zSynk
make test
make build

# Device A
export SYNK_DIR=/tmp/synk-a
./bin/synk init --name "Studio Mac"
./bin/synk enable --preset obsidian --path ~/Notes
./bin/synk serve

# Device B (other terminal)
export SYNK_DIR=/tmp/synk-b
./bin/synk init --name "iPhone"
./bin/synk enable --preset obsidian --path /tmp/notes-b
# pair, then:
./bin/synk sync --addr 127.0.0.1:7420 --folder obsidian
```

The Mac and iOS apps talk to the same daemon over `http://127.0.0.1:7421` (loopback only).

## Using the relay

When two devices have no working direct connection (NAT, different networks),
run your own relay from this repository and point both devices at it:

```bash
make build && ./bin/synk-relay -addr :7430 -cert CERT.pem -key KEY.pem
# on each device:
./bin/synk relay wss://relay.example.com
```

The relay forwards encrypted traffic only: it sees room names, never keys or
files. `synk relay` with no argument shows what is set; `synk relay clear`
removes it. See [docs/PROTOCOL.md](docs/PROTOCOL.md) for the wire protocol.

## Selective sync

A device can leave a subtree alone while the others sync it in full. The
patterns are per device — they never travel the wire, and they never turn
into deletions: ignoring a path that already synced keeps the local copy,
and a peer's delete of an ignored path does not delete it here. Last
matching pattern wins, so `!` re-includes; an ignored directory is not
scanned into, so a re-include cannot rescue paths under an excluded
directory. See [decision 0015](docs/decisions/0015-selective-sync-is-per-device-ignore-patterns.md).

```bash
./bin/synk ignore --library obsidian                      # list
./bin/synk ignore --library obsidian --add 'Archive/**'   # add (repeatable)
./bin/synk ignore --library obsidian --remove 'Archive/**'
./bin/synk ignore --library obsidian --clear
```

## History and mass deletes

Before a sync replaces or deletes a file, zSynk keeps a copy in the vault:
`synk versions` lists them and `synk restore` puts one back. How much
history to keep is yours to choose. By default the vault keeps 20 versions
of each file, for 30 days, in 10 GiB; in each limit, 0 is no limit. No
limit ever removes a file's last copy, so the vault can go over its size
limit with deleted files' copies, and `synk doctor` says when it does.

A device that finds more than 50 deletes at once, or a tenth of a library,
holds them until you confirm or restore them, and so does each device a
mass delete reaches. The copies a confirmed mass delete leaves stay in the
vault, beyond every limit, until you release them. See
[decision 0021](docs/decisions/0021-the-vault-keeps-last-copies-and-holds-incoming-mass-deletes.md).

```bash
./bin/synk vault                                   # limits and usage
./bin/synk vault set --keep 0 --max-size 200GB     # every version, up to 200 GB
./bin/synk confirm-deletes --library obsidian      # or restore-deletes
./bin/synk vault release --library obsidian        # let the limits apply again
./bin/synk vault clear --older-than 365            # remove copies over a year old
```

## Encryption at rest

The transfer path is already encrypted — peers talk over mutual TLS and
the relay only sees ciphertext. The disk was the gap: the vault (kept
versions and quarantined bytes) and the blob store (live content) sat in
plain text in the data directory.

`synk encrypt` seals both under a key derived from a passphrase
(Argon2id). Every file is self-describing — sealed files carry a magic
header, plain files read as before — so a crash mid-migration leaves a
mixed store that still opens. The data folder never holds the
passphrase; a small check file verifies it before anything is read. Spaces at either end of
the passphrase don't count, however it's given.

```bash
./bin/synk encrypt                          # prompt twice
./bin/synk encrypt --passphrase '...'       # or pass it (visible in ps)
./bin/synk encrypt --off --passphrase '...' # unseal
```

A daemon that must start against an encrypted store sets
`SYNK_VAULT_PASSPHRASE`, or reads the passphrase from the first line of
standard input with `synk serve --passphrase-stdin`. The Mac app turns
encryption on and off in Settings, keeps the passphrase in your login
keychain, and hands it to the daemon that way
([decision 0029](docs/decisions/0029-the-mac-app-keeps-the-passphrase-in-the-keychain.md)).
Losing the passphrase loses the local version
history and content; the other devices still hold their copies, so a
re-pair and re-sync rebuilds the library. See
[decision 0016](docs/decisions/0016-vault-and-blob-stores-are-encrypted-at-rest.md).

## Safety rules (non-negotiable)

1. Never propagate a delete from an incomplete scan.
2. Never write bytes whose hash does not match.
3. Never apply a package until the whole tree verifies.
4. Snapshot before overwrite.
5. Conflicts are extra files, not dropped sides.

## Docs

- [Architecture](docs/ARCHITECTURE.md)
- [Threat model](docs/THREAT_MODEL.md)
- [App presets](docs/APPS.md)
- [Xcode / companion apps](docs/XCODE.md)
- [Peer protocol](docs/PROTOCOL.md)
- [Assessment (October 2026)](docs/ASSESSMENT.md)
- [Roadmap](ROADMAP.md)

## Web Pages

The public web pages about zSynk, to be checked and brought current with every release and every change a visitor can see:

- None yet. This repository is the only public page. A page that is published is listed here with its address, and carries the release notes of each public version.

## Contributing

Issues and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. Report security problems privately, as [SECURITY.md](SECURITY.md) describes, never in a public issue.

## License

Apache-2.0. Copyright 2026 Corey J. Mahler. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
