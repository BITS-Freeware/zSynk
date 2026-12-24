import XCTest
@testable import Synk

/// The app starts the daemon on an encrypted data folder with the
/// passphrase on a pipe, and says why when the daemon won't start
/// (decision 0029, the audit's A5).
final class DaemonPassphraseTests: XCTestCase {
    override func setUpWithError() throws {
        let daemon = DaemonFixture.daemonPath
        try XCTSkipUnless(FileManager.default.isExecutableFile(atPath: daemon), "run make build so bin/synk exists")
    }

    @MainActor
    func testAnEncryptedDataFolderStartsWithItsPassphrase() async throws {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("synk-swift-unlock-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: dir) }
        let port = try DaemonFixture.freePort()
        let config = #"{"version":1,"listen":"127.0.0.1:0","api":"127.0.0.1:\#(port)"}"#
        try config.write(to: dir.appendingPathComponent("config.json"), atomically: true, encoding: .utf8)
        let daemon = Daemon(dataDirectory: dir, executable: URL(fileURLWithPath: DaemonFixture.daemonPath))
        defer { daemon.stop() }

        let client = try await daemon.startIfNeeded()
        try await client.enableEncryption(passphrase: "correct horse")
        XCTAssertTrue(daemon.vaultEncrypted, "the data folder has no key check after encrypting")
        let reported = try await client.status().vaultEncrypted
        XCTAssertEqual(reported, true)
        try await stop(daemon)

        for wrong: String? in [nil, "wrong horse"] {
            do {
                _ = try await daemon.startIfNeeded(passphrase: wrong)
                XCTFail("the daemon started with passphrase \(String(describing: wrong))")
                try await stop(daemon)
            } catch let exit as DaemonExit {
                XCTAssertTrue(exit.vaultLocked, "the daemon stopped for another reason: \(exit.reason)")
            }
        }

        let unlocked = try await daemon.startIfNeeded(passphrase: "correct horse")
        let stillEncrypted = try await unlocked.status().vaultEncrypted
        XCTAssertEqual(stillEncrypted, true)
        try await unlocked.disableEncryption(passphrase: "correct horse")
        XCTAssertFalse(daemon.vaultEncrypted, "the key check is still there after turning encryption off")
        try await stop(daemon)

        // A passphrase for versions that aren't encrypted is refused, so a
        // missing key check can't quietly turn encryption off.
        do {
            _ = try await daemon.startIfNeeded(passphrase: "correct horse")
            XCTFail("a passphrase started a daemon whose versions aren't encrypted")
        } catch let exit as DaemonExit {
            XCTAssertTrue(exit.vaultNotEncrypted, "the daemon stopped for another reason: \(exit.reason)")
        }
    }

    /// The keychain keeps one passphrase per data folder, replaces it, and
    /// forgets it.
    func testThePassphraseRoundTripsThroughTheKeychain() throws {
        let folder = FileManager.default.temporaryDirectory.appendingPathComponent("synk-keychain-\(UUID().uuidString)")
        let store = VaultPassphrase(dataDirectory: folder, service: "com.bristleconeit.zsynk.tests")
        do {
            try store.save("correct horse")
        } catch let refused as KeychainError {
            throw XCTSkip("no keychain to write to here: \(refused.localizedDescription)")
        }
        defer { try? store.forget() }
        XCTAssertEqual(try store.read(), "correct horse")
        try store.save("battery staple")
        XCTAssertEqual(try store.read(), "battery staple")
        let other = VaultPassphrase(dataDirectory: folder.appendingPathComponent("other"),
                                    service: "com.bristleconeit.zsynk.tests")
        XCTAssertNil(try other.read(), "another data folder read this one's passphrase")
        try store.forget()
        XCTAssertNil(try store.read())
        try store.forget()
    }

    @MainActor
    private func stop(_ daemon: Daemon) async throws {
        daemon.stop()
        for _ in 0..<100 where daemon.isRunning {
            try await Task.sleep(nanoseconds: 100_000_000)
        }
        XCTAssertFalse(daemon.isRunning, "the daemon didn't stop")
    }
}
