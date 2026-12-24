import Foundation
import Security

/// The passphrase that opens this Mac's encrypted versions, kept in the
/// login keychain (decision 0029). The app reads it only to start the
/// daemon, and hands it over a pipe: it is never written to the data
/// folder, the daemon's environment, or its arguments.
struct VaultPassphrase {
    /// One item per data folder, so a second data folder keeps its own.
    let dataDirectory: URL
    var service = "com.bristleconeit.zsynk.vault"

    private var query: [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: dataDirectory.standardizedFileURL.path
        ]
    }

    /// The saved passphrase, or nil if there is none.
    func read() throws -> String? {
        var search = query
        search[kSecReturnData as String] = true
        search[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        let status = SecItemCopyMatching(search as CFDictionary, &item)
        if status == errSecItemNotFound {
            return nil
        }
        guard status == errSecSuccess else {
            throw KeychainError(status: status)
        }
        guard let data = item as? Data, let passphrase = String(data: data, encoding: .utf8) else {
            throw KeychainError(status: errSecDecode)
        }
        return passphrase
    }

    /// Saves the passphrase, replacing any saved before.
    func save(_ passphrase: String) throws {
        let data = Data(passphrase.utf8)
        let updated = SecItemUpdate(query as CFDictionary, [kSecValueData as String: data] as CFDictionary)
        if updated == errSecSuccess {
            return
        }
        guard updated == errSecItemNotFound else {
            throw KeychainError(status: updated)
        }
        var item = query
        item[kSecValueData as String] = data
        item[kSecAttrLabel as String] = "zSynk encryption passphrase"
        let added = SecItemAdd(item as CFDictionary, nil)
        guard added == errSecSuccess else {
            throw KeychainError(status: added)
        }
    }

    /// Removes the saved passphrase, if there is one.
    func forget() throws {
        let status = SecItemDelete(query as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else {
            throw KeychainError(status: status)
        }
    }
}

/// A keychain call that failed, with the system's words for why.
struct KeychainError: LocalizedError {
    let status: OSStatus

    var errorDescription: String? {
        let reason = SecCopyErrorMessageString(status, nil) as String? ?? "error \(status)"
        return "The keychain refused: \(reason)"
    }
}
