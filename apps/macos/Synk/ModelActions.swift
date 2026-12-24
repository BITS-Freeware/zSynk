import Foundation

// What the Mac app's screens for history, devices, and settings ask the
// daemon to do (the audit's A5 and A7). Each action says how it went in
// `notice` or `error`, and refreshes what the screens show.
extension SynkModel {
    /// The versions the vault keeps of a library's files, newest first.
    func versions(of library: LibraryState) async -> [SynkVersion] {
        guard let client else { return [] }
        do {
            return try await client.versions(libraryID: library.libraryID)
        } catch {
            self.error = "Reading the history failed: \(error.localizedDescription)"
            return []
        }
    }

    /// Puts a version back. What it replaces is kept as a version too.
    func restoreVersion(_ version: SynkVersion, in library: LibraryState) async {
        guard let client else { return }
        do {
            try await client.restore(libraryID: library.libraryID, path: version.path, version: version.id)
            notice = "Put back \(version.path). What was there is in the history too."
            error = nil
            await refresh()
        } catch {
            self.error = "Putting it back failed: \(error.localizedDescription)"
        }
    }

    /// Lets the history limits apply to the copies mass deletes left.
    func releaseCopies(_ library: LibraryState) async {
        guard let client else { return }
        do {
            let released = try await client.releaseVault(libraryID: library.libraryID)
            notice = "Released \(released) copies. Your history limits apply to them now."
            error = nil
        } catch {
            self.error = "Releasing them failed: \(error.localizedDescription)"
        }
    }

    /// Replaces the patterns for what this Mac leaves out of a library.
    func setIgnore(_ library: LibraryState, patterns: [String]) async {
        guard let client else { return }
        do {
            _ = try await client.setIgnore(libraryID: library.libraryID, patterns: patterns)
            notice = patterns.isEmpty ? "This Mac syncs all of \(library.label)."
                : "Saved \(patterns.count) patterns for \(library.label)."
            error = nil
            await refresh()
        } catch {
            self.error = "Saving the patterns failed: \(error.localizedDescription)"
        }
    }

    /// Forgets a paired device. Nothing syncs with it any more, and no
    /// files are removed.
    func unpair(_ peer: SynkPeer) async {
        guard let client else { return }
        do {
            try await client.unpair(deviceID: peer.deviceId)
            notice = "Unpaired \(peer.name)."
            error = nil
            await refresh()
        } catch {
            self.error = "Unpairing failed: \(error.localizedDescription)"
        }
    }

    /// Sets the relay, or clears it when the URL is empty.
    func setRelay(_ url: String) async {
        guard let client else { return }
        do {
            let saved = try await client.setRelay(url.trimmingCharacters(in: .whitespacesAndNewlines))
            notice = saved.isEmpty ? "No relay: this Mac syncs on its own network only." : "Saved the relay."
            error = nil
            await refresh()
        } catch {
            self.error = "Saving the relay failed: \(error.localizedDescription)"
        }
    }

    /// Sets how much history to keep. How much is the user's choice.
    func setVaultLimits(_ limits: VaultLimits) async {
        guard let client else { return }
        do {
            _ = try await client.setVaultLimits(limits)
            notice = "Saved the history limits."
            error = nil
            await refresh()
        } catch {
            self.error = "Saving the history limits failed: \(error.localizedDescription)"
        }
    }

    /// Encrypts the versions and copies this Mac keeps. The passphrase is
    /// saved in the keychain first: if the daemon is still sealing when
    /// the request gives up, its next start needs the passphrase. If
    /// nothing was encrypted, what the keychain held before is put back.
    func enableEncryption(_ typed: String) async -> Bool {
        guard let client else { return false }
        let passphrase = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        let keychain = savedPassphrase
        let before = try? keychain.read()
        let wasEncrypted = daemon.vaultEncrypted
        do {
            try keychain.save(passphrase)
        } catch {
            self.error = "Encryption stays off: the keychain didn't keep the passphrase. \(error.localizedDescription)"
            return false
        }
        do {
            try await client.enableEncryption(passphrase: passphrase)
            notice = "The versions on this Mac are encrypted, and the passphrase is in your keychain."
            error = nil
            await refresh()
            return true
        } catch {
            if wasEncrypted || !daemon.vaultEncrypted {
                if let before {
                    try? keychain.save(before)
                } else {
                    try? keychain.forget()
                }
                self.error = "Encryption stays off: \(error.localizedDescription)"
            } else {
                self.error = "zSynk may still be encrypting: \(error.localizedDescription) "
                    + "The passphrase stays in your keychain."
            }
            await refresh()
            return false
        }
    }

    /// Turns encryption off, which needs the passphrase, and then forgets
    /// the saved one. If turning it off fails part way, the versions stay
    /// encrypted and the passphrase stays saved.
    func disableEncryption(_ typed: String) async -> Bool {
        guard let client else { return false }
        let passphrase = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        do {
            try await client.disableEncryption(passphrase: passphrase)
        } catch {
            self.error = "Encryption stays on: \(error.localizedDescription)"
            await refresh()
            return false
        }
        do {
            try savedPassphrase.forget()
            notice = "Encryption is off. The versions on this Mac are no longer encrypted."
            error = nil
        } catch {
            self.error = "Encryption is off, but the keychain still holds the passphrase: "
                + error.localizedDescription
        }
        await refresh()
        return true
    }
}
