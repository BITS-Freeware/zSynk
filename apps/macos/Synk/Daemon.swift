import Foundation

/// Keeps the bundled `synk` daemon running and answers where it is. The
/// app never writes the data folder itself: the daemon is the only writer
/// (the single-writer rule), and the app talks to it through the local
/// API with the token the daemon made.
@MainActor
final class Daemon: ObservableObject {
    /// Where the daemon keeps everything: the data folder under
    /// Application Support.
    let dataDirectory: URL
    /// How the app reaches the API. The daemon's config picks the port;
    /// the app follows what the config says once it exists.
    @Published private(set) var apiAddress: String

    @Published private(set) var up = false
    @Published private(set) var lastError: String?

    private var process: Process?
    /// The daemon to run: the one in this app's bundle, unless a test
    /// names another.
    private let executable: URL?

    nonisolated static var defaultDataDirectory: URL {
        let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        return support.appendingPathComponent("Synk", isDirectory: true)
    }

    init(dataDirectory: URL = Daemon.defaultDataDirectory, executable: URL? = nil) {
        self.dataDirectory = dataDirectory
        self.executable = executable
        apiAddress = "127.0.0.1:7421"
    }

    /// Whether the versions the data folder keeps are encrypted: the
    /// daemon then needs the passphrase to start. The app only reads the
    /// data folder; the daemon is its only writer.
    var vaultEncrypted: Bool {
        FileManager.default.fileExists(atPath: dataDirectory.appendingPathComponent("vault/keycheck.json").path)
    }

    /// Whether the daemon this app started is still running.
    var isRunning: Bool {
        process?.isRunning == true
    }

    /// The daemon inside this app's bundle, next to the app's own binary.
    /// It's named synk-daemon because "synk" would overwrite the app
    /// binary itself on a case-insensitive volume.
    var bundledExecutable: URL? {
        Bundle.main.executableURL?.deletingLastPathComponent().appendingPathComponent("synk-daemon")
    }

    /// A client for the daemon serving this data folder, if one answers.
    /// A daemon someone started by hand (synk serve) counts.
    func running() async -> SynkClient? {
        readAPIAddress()
        guard let client = try? SynkClient(base: SynkClient.base(apiAddress: apiAddress),
                                           dataDirectory: dataDirectory),
              let health = try? await client.health(), health.ok else {
            return nil
        }
        up = true
        lastError = nil
        return client
    }

    /// Makes sure a daemon is serving this data folder, and returns a
    /// client for it. A daemon already running is reused rather than
    /// replaced; otherwise this starts one, with the passphrase when the
    /// versions are encrypted. A daemon that stops while starting throws
    /// DaemonExit with the reason it gave.
    func startIfNeeded(passphrase: String? = nil) async throws -> SynkClient {
        try FileManager.default.createDirectory(at: dataDirectory, withIntermediateDirectories: true)
        if let client = await running() {
            return client
        }
        guard let exe = executable ?? bundledExecutable, FileManager.default.isExecutableFile(atPath: exe.path) else {
            throw SynkAPIError(status: 0, message: "the zSynk app doesn't carry the synk daemon; rebuild the app")
        }
        let launched = try launchDaemon(at: exe, passphrase: passphrase)
        // The daemon needs a moment: the first run makes an identity, and
        // an encrypted vault's passphrase takes a moment to check.
        for attempt in 0..<100 {
            if let client = await running() {
                return client
            }
            if !launched.isRunning {
                up = false
                throw DaemonExit(reason: lastLogLine())
            }
            try await Task.sleep(nanoseconds: 100_000_000 + UInt64(attempt) * 5_000_000)
        }
        up = false
        throw SynkAPIError(status: 0, message: "the zSynk daemon didn't start")
    }

    private func launchDaemon(at exe: URL, passphrase: String?) throws -> Process {
        if let process, process.isRunning {
            return process
        }
        let p = Process()
        p.executableURL = exe
        var env = ProcessInfo.processInfo.environment
        env["SYNK_DIR"] = dataDirectory.path
        // The passphrase comes from the keychain over a pipe, or not at
        // all: never from whatever environment the app was opened with.
        env.removeValue(forKey: "SYNK_VAULT_PASSPHRASE")
        p.environment = env
        if let passphrase {
            // Written before the daemon starts: the line waits in the
            // pipe, and the pipe is closed, so the daemon reads one line
            // and the end of input.
            let input = Pipe()
            try input.fileHandleForWriting.write(contentsOf: Data((passphrase + "\n").utf8))
            try input.fileHandleForWriting.close()
            p.standardInput = input
            p.arguments = ["serve", "--passphrase-stdin"]
        } else {
            p.standardInput = FileHandle.nullDevice
            p.arguments = ["serve"]
        }
        let log = logURL
        FileManager.default.createFile(atPath: log.path, contents: nil)
        p.standardOutput = try FileHandle(forWritingTo: log)
        p.standardError = p.standardOutput
        p.terminationHandler = { [weak self] finished in
            Task { @MainActor in
                self?.processDidExit(finished)
            }
        }
        try p.run()
        process = p
        return p
    }

    private func processDidExit(_ p: Process) {
        guard process === p else { return }
        process = nil
        up = false
    }

    /// Where the daemon this app starts writes what it prints. Each start
    /// begins it afresh.
    private var logURL: URL {
        dataDirectory.appendingPathComponent("app-daemon.log")
    }

    /// The last thing the daemon printed: why it stopped, when it stops
    /// while starting.
    private func lastLogLine() -> String {
        let text = (try? String(contentsOf: logURL, encoding: .utf8)) ?? ""
        let line = text.split(whereSeparator: \.isNewline).last.map(String.init) ?? ""
        return line.hasPrefix("synk: ") ? String(line.dropFirst(6)) : line
    }

    /// Reads the API address from the daemon's config, so an unusual port
    /// still works.
    private func readAPIAddress() {
        let url = dataDirectory.appendingPathComponent("config.json")
        guard let data = try? Data(contentsOf: url),
              let cfg = try? JSONDecoder().decode(DaemonConfig.self, from: data),
              !cfg.api.isEmpty else {
            return
        }
        apiAddress = cfg.api
    }

    func stop() {
        process?.terminate()
    }
}

/// The daemon stopped while starting, with the reason it printed.
struct DaemonExit: LocalizedError {
    let reason: String

    /// The daemon refused the passphrase it was given, or had none for an
    /// encrypted vault.
    var vaultLocked: Bool {
        reason.contains("vault: encrypted")
    }

    /// The daemon was given a passphrase, but the versions aren't
    /// encrypted. It refuses, so that a missing key check can't quietly
    /// turn encryption off.
    var vaultNotEncrypted: Bool {
        reason.contains("vault: not encrypted")
    }

    var errorDescription: String? {
        if reason.contains("does not open this vault") {
            return "That passphrase doesn't open this Mac's encrypted versions."
        }
        if vaultLocked {
            return "This Mac's versions are encrypted. Enter the passphrase to start syncing."
        }
        if vaultNotEncrypted {
            return "zSynk has a saved passphrase, but this Mac's versions aren't encrypted. "
                + "If you turned encryption off with the synk command, forget the saved passphrase."
        }
        return reason.isEmpty ? "the zSynk daemon stopped while starting" : "the zSynk daemon stopped: \(reason)"
    }
}

private struct DaemonConfig: Decodable {
    let api: String
}

extension SynkClient {
    static func base(apiAddress: String) -> URL {
        URL(string: "http://\(apiAddress)")!
    }
}
