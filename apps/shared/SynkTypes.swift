import Foundation

// MARK: - Types mirroring the daemon's JSON

struct SynkHealth: Codable {
    let ok: Bool
    let name: String
}

/// The device, its libraries, and its peers, as `GET /v1/status` answers.
struct SynkStatus: Codable {
    let deviceId: String
    let name: String
    let listen: String?
    let api: String?
    /// The relay this device dials when a direct connection fails.
    let relay: String?
    /// Whether the versions and copies the device keeps are encrypted.
    let vaultEncrypted: Bool?
    let vault: VaultState?
    let libraries: [LibraryState]
    let peers: [SynkPeer]

    /// Whether `peer` has unpaired this device, as its last answer said.
    func isUnpaired(by peer: SynkPeer) -> Bool {
        libraries.contains { library in
            library.devices.contains { $0.deviceId == peer.deviceId && $0.unpaired == true }
        }
    }
}

/// How much history the vault keeps, and what it holds (decision 0021).
struct VaultState: Codable {
    let limits: VaultLimits
    let usage: VaultUsage
}

/// The vault's limits. In each, 0 is no limit.
struct VaultLimits: Codable, Equatable {
    var keepVersions: Int
    var maxAgeDays: Int
    var maxBytes: Int64
}

/// What the vault held at its last tidy. `held` counts the copies mass
/// deletes left, which no limit removes until the user releases them.
struct VaultUsage: Codable {
    let known: Bool
    let bytes: Int64
    let held: Int
    let heldBytes: Int64
    let maxBytes: Int64
}

/// A library as the config holds it: what enable, pause, and resume
/// answer with. The fuller view with counts and errors is `LibraryState`.
struct SynkLibrary: Codable, Identifiable {
    let id: String
    let preset: String
    let label: String
    let path: String
    let paused: Bool
    let shareWith: [String]?
    /// This device's own ignore patterns for the library.
    let ignore: [String]?
}

/// One library on this device. `paused` is true while `synk pause` holds it.
struct LibraryState: Codable, Identifiable {
    var id: String { libraryID }
    let libraryID: String
    let preset: String
    let label: String
    let path: String
    let paused: Bool
    let files: Int
    let devices: [DeviceSync]
    let heldDeletes: [String]?
    let placeholders: [String]?
    let scanErrors: [String]?
    let skipped: [String]?
    let busy: [String]?
    let error: String?
    /// This device's own ignore patterns for the library.
    let ignore: [String]?

    enum CodingKeys: String, CodingKey {
        case libraryID = "id"
        case preset, label, path, paused, files, devices
        case heldDeletes, placeholders, scanErrors, skipped, busy, error, ignore
    }
}

/// How a library has synced with one device since the daemon started.
struct DeviceSync: Codable, Identifiable {
    var id: String { deviceId }
    let deviceId: String
    let name: String
    let lastSync: Date?
    let failures: Int?
    let error: String?
    let errorAt: Date?
    let retryAt: Date?
    /// Whether the device isn't paired with this one any more.
    let unpaired: Bool?
}

/// A paired device.
struct SynkPeer: Codable, Identifiable {
    var id: String { deviceId }
    let deviceId: String
    let name: String
    let publicKey: String
    let addresses: [String]?
    let pairedAt: Date
    let lastSeen: Date?
}

/// A preset from the app catalog. `platforms` says where the preset can
/// be used, so the apps offer only what works on the device they run on.
struct Preset: Codable, Identifiable {
    let id: String
    let name: String
    let summary: String
    let kind: String
    let platforms: [String]?
    let hint: String
    let warning: String?
    let iosHint: String?
}

struct CatalogResponse: Codable {
    let catalog: [Preset]
    let discovered: [DiscoveredApp]
}

/// An app the daemon found on this Mac, with where its files live.
struct DiscoveredApp: Codable, Identifiable {
    var id: String { preset.id }
    let preset: Preset
    let paths: [String]
    /// Paths under iCloud Drive or another cloud provider. Synk won't sync
    /// those in place; the UI offers to move the library to a local folder.
    let cloudPaths: [String]
}

/// A version the vault keeps of a file.
struct SynkVersion: Codable, Identifiable {
    let id: String
    let path: String
    /// "file" or "package".
    let kind: String
    let hash: String
    let at: Date
    /// "pre-overwrite" for replaced content, "pre-delete" for deleted
    /// content, and "pre-mass-delete" for content a mass delete removed.
    let reason: String
    let size: Int64
    /// True while a mass delete's copy is kept beyond every limit.
    let held: Bool?
}

/// What another device needs to pair with this one.
struct PairOffer: Codable {
    let code: String
    let token: String
    let deviceId: String
    let name: String
    let fingerprint: String
    let addresses: [String]
    /// A synk://pair link that carries all of the above.
    let qr: String
    let listen: String?
    let expiresAt: Date
}

/// Something that happened on the device, from `GET /v1/events`.
struct SynkEvent: Codable, Identifiable {
    let at: Date
    /// scan, sync, deletes, pairing, library, or peer.
    let kind: String
    let library: String?
    let device: String?
    /// info, or warning for what needs a person.
    let level: String?
    let message: String

    var id: String { "\(at.timeIntervalSince1970)-\(kind)-\(message)" }
}

extension SynkVersion {
    /// Versions of different files can share an ID, so lists key them by
    /// path too.
    var listID: String { "\(path)\u{0}\(id)" }

    /// Why the vault kept this version, in words.
    var why: String {
        switch reason {
        case "pre-overwrite": return "before it was replaced"
        case "pre-delete": return "before it was deleted"
        case "pre-mass-delete":
            return held == true ? "before a mass delete, kept until released" : "before a mass delete"
        default: return reason
        }
    }
}

/// What `deletes/restore` answers: the files it put back, and why some
/// couldn't be put back yet, if any.
struct RestoredDeletes: Codable {
    let paths: [String]
    let warning: String?
}

/// An error the daemon answered with: its message, the HTTP status, and
/// the API path that failed.
struct SynkAPIError: Error, Decodable {
    let status: Int
    let message: String
    var path: String = ""

    var localizedDescription: String { path.isEmpty ? message : "\(path): \(message)" }
}
