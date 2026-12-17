# 0029: The Mac app keeps the encryption passphrase in the keychain

Date: 2026-12-17

## Context

Decision 0016 encrypts the vault and the blob store under a passphrase, and a daemon that opens an encrypted store reads it from `SYNK_VAULT_PASSPHRASE`. The Mac app starts the daemon and had no way to supply it, so once `synk encrypt` had run, the app's daemon refused to start and nothing synced (the 2026-12-17 audit's A5). The app also had no way to turn encryption on, or any screen for the history zSynk keeps, unpairing, the relay, or ignore patterns (A7).

Three ways to hand the daemon the passphrase were weighed. The environment is readable by other programs the user runs (`ps` shows it), and so are a process's arguments. A file in the data folder would sit next to the store it protects. A pipe is read once by the daemon and is visible to nothing else.

## Decision

- The Mac app keeps the passphrase in the user's login keychain, as a generic password for the service `com.bristleconeit.zsynk.vault`, one item per data folder.
- To start the daemon on an encrypted store, the app runs `synk serve --passphrase-stdin` and writes the passphrase, one line, into the daemon's standard input before it starts. The daemon reads that line and nothing more. The app removes `SYNK_VAULT_PASSPHRASE` from the environment it gives the daemon, so the keychain is the only source.
- When the store is encrypted and the keychain holds no passphrase, or the one it holds doesn't open the store, the app asks for it before it starts syncing, and saves it once the daemon has opened the store with it.
- A passphrase given for a store that isn't encrypted is refused, as `SYNK_VAULT_PASSPHRASE` always was: otherwise deleting the key check would quietly turn encryption off. The app explains this and offers to forget the saved passphrase, for a store whose encryption was turned off with the `synk` command.
- Turning encryption on from the app saves the passphrase first. If the daemon then refuses and nothing was encrypted, the app puts back what the keychain held before. If the request gives up while the daemon is still encrypting, the passphrase stays saved, because the next start needs it. Turning encryption off forgets it only after the daemon has finished.
- The engine takes the passphrase as an argument (`engine.OpenWithPassphrase`); `engine.Open` still reads `SYNK_VAULT_PASSPHRASE`, so the command line and a hand-run daemon work as before.

## Consequences

- Encryption works with the Mac app: the user turns it on in Settings, and the app starts syncing after a restart without asking.
- Anyone who can read the user's login keychain can read the passphrase, so encryption no longer protects the store from someone signed in as the user. It still protects it where decision 0016 aimed it: a stolen disk, a disk image, or a backup that doesn't carry the keychain. A user who wants the passphrase asked for at every start can delete the keychain item, and the app asks again.
- An ad-hoc signed build changes its signature with every build, and macOS asks once whether the new build may read the item. The Developer ID–signed build keeps one signature.
- The keychain, the prompt, and the pipe can only be checked on a Mac; `apps/tests` covers the pipe and the keychain item, and the Go tests cover `--passphrase-stdin` and `OpenWithPassphrase`.
