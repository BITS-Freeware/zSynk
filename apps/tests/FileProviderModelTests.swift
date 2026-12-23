import XCTest
import FileProvider
import UniformTypeIdentifiers
@testable import Synk

/// The one spelling of a path: what the file system answers for it.
/// macOS reports temporary directories as /var/folders/... but
/// enumerates their contents as /private/var/folders/...; realpath(3)
/// resolves both to the same real path.
private func realpath(_ path: String) -> String {
    path.withCString { p in
        guard let resolved = realpath(p, nil) else { return path }
        return String(cString: resolved)
    }
}

/// The File Provider model (decision 0011): the snapshot of the synced
/// tree, the diff between snapshots, the change report the extension
/// serves, and the item identifiers. These run on macOS against a
/// fixture directory, so the logic the extension and the app share is
/// tested without a simulator.
final class FileProviderModelTests: XCTestCase {
    private var root: URL!

    override func setUpWithError() throws {
        root = FileManager.default.temporaryDirectory
            .appendingPathComponent("synk-fp-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
    }

    override func tearDownWithError() throws {
        try? FileManager.default.removeItem(at: root)
    }

    private func makeTree() throws {
        let obsidian = root.appendingPathComponent("Obsidian", isDirectory: true)
        try FileManager.default.createDirectory(at: obsidian, withIntermediateDirectories: true)
        try "hello".write(to: obsidian.appendingPathComponent("note.md"), atomically: true, encoding: .utf8)
        let folder = obsidian.appendingPathComponent("Daily", isDirectory: true)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        try "2026-11-17".write(to: folder.appendingPathComponent("2026-11-17.md"), atomically: true, encoding: .utf8)
        let keynote = root.appendingPathComponent("Keynote", isDirectory: true)
        try FileManager.default.createDirectory(at: keynote, withIntermediateDirectories: true)
        try "deck".write(to: keynote.appendingPathComponent("deck.key"), atomically: true, encoding: .utf8)
    }

    func testSnapshotWalksTheTree() throws {
        try makeTree()
        let items = FileProviderModel.snapshot(librariesRoot: root)
        let byID = Dictionary(uniqueKeysWithValues: items.map { ($0.id, $0) })

        XCTAssertEqual(items.count, 6, "expected the two libraries, one folder and three files: \(items.map(\.id))")
        XCTAssertEqual(byID["synk/Obsidian"]?.isDirectory, true)
        XCTAssertEqual(byID["synk/Keynote"]?.isDirectory, true)
        XCTAssertEqual(byID["synk/Obsidian"]?.parent, FileProviderModel.rootID)
        XCTAssertEqual(byID["synk/Obsidian/note.md"]?.parent, "synk/Obsidian")
        XCTAssertEqual(byID["synk/Obsidian/Daily/2026-11-17.md"]?.parent, "synk/Obsidian/Daily")
        XCTAssertEqual(byID["synk/Obsidian/note.md"]?.size, 5)
        XCTAssertEqual(byID["synk/Obsidian/note.md"]?.name, "note.md")
        // The stored path is the file's real path: the extension serves
        // content straight from it. Enumerated URLs canonicalize the
        // spelling (/var/folders/... becomes /private/var/...), so
        // compare both sides through realpath(3), the one true spelling.
        XCTAssertEqual(byID["synk/Obsidian/note.md"]?.path,
                       realpath(root.appendingPathComponent("Obsidian/note.md").path))
    }

    func testSnapshotSkipsHiddenFiles() throws {
        try makeTree()
        let obsidian = root.appendingPathComponent("Obsidian", isDirectory: true)
        try "secret".write(to: obsidian.appendingPathComponent(".hidden"), atomically: true, encoding: .utf8)
        let items = FileProviderModel.snapshot(librariesRoot: root)
        XCTAssertFalse(items.contains { $0.name == ".hidden" }, "hidden files must not surface in Files")
    }

    func testDiffFindsInsertsUpdatesAndRemovals() throws {
        try makeTree()
        let before = FileProviderModel.snapshot(librariesRoot: root)

        // Insert, update, remove. The insert is a new directory with a
        // file in it: the File Provider needs the parent item before the
        // child, so the diff must report both, parent first.
        let obsidian = root.appendingPathComponent("Obsidian", isDirectory: true)
        let inbox = root.appendingPathComponent("Inbox", isDirectory: true)
        try FileManager.default.createDirectory(at: inbox, withIntermediateDirectories: true)
        try "new".write(to: obsidian.appendingPathComponent("new.md"), atomically: true, encoding: .utf8)
        try "sorted".write(to: inbox.appendingPathComponent("inbox.md"), atomically: true, encoding: .utf8)
        let note = obsidian.appendingPathComponent("note.md")
        try "hello, updated".write(to: note, atomically: true, encoding: .utf8)
        try FileManager.default.setAttributes(
            [.modificationDate: Date(timeIntervalSinceNow: 3600)], ofItemAtPath: note.path)
        try FileManager.default.removeItem(at: root.appendingPathComponent("Keynote"))

        let after = FileProviderModel.snapshot(librariesRoot: root)
        let diff = FileProviderModel.diff(old: before, new: after)

        XCTAssertEqual(diff.inserted.map(\.id),
                       ["synk/Inbox", "synk/Inbox/inbox.md", "synk/Obsidian/new.md"],
                       "a new folder must be reported before its children")
        XCTAssertEqual(diff.updated.map(\.id), ["synk/Obsidian/note.md"],
                       "a folder whose mtime changed is not an update")
        XCTAssertTrue(diff.removed.contains("synk/Keynote"), "the removed library must be in the diff: \(diff.removed)")
        XCTAssertTrue(diff.removed.contains("synk/Keynote/deck.key"))
    }

    func testDiffIsEmptyWhenNothingChanged() throws {
        try makeTree()
        let before = FileProviderModel.snapshot(librariesRoot: root)
        let after = FileProviderModel.snapshot(librariesRoot: root)
        XCTAssertTrue(FileProviderModel.diff(old: before, new: after).isEmpty)
    }

    func testReportBuildsUpsertsAndRemovals() throws {
        try makeTree()
        let before = FileProviderModel.snapshot(librariesRoot: root)
        let obsidian = root.appendingPathComponent("Obsidian", isDirectory: true)
        try "new".write(to: obsidian.appendingPathComponent("new.md"), atomically: true, encoding: .utf8)
        try FileManager.default.removeItem(at: root.appendingPathComponent("Keynote"))
        let after = FileProviderModel.snapshot(librariesRoot: root)

        let report = FileProviderModel.report(old: before, new: after)
        XCTAssertEqual(report.upserted.map { $0.itemIdentifier.rawValue }, ["synk/Obsidian/new.md"])
        XCTAssertTrue(report.removed.contains(NSFileProviderItemIdentifier("synk/Keynote")),
                      "the removed library must be reported: \(report.removed.map(\.rawValue))")
        XCTAssertTrue(report.removed.contains(NSFileProviderItemIdentifier("synk/Keynote/deck.key")))
    }

    func testReportIsEmptyWhenNothingChanged() throws {
        try makeTree()
        let before = FileProviderModel.snapshot(librariesRoot: root)
        let after = FileProviderModel.snapshot(librariesRoot: root)
        let report = FileProviderModel.report(old: before, new: after)
        XCTAssertTrue(report.upserted.isEmpty)
        XCTAssertTrue(report.removed.isEmpty)
    }

    func testIDsRoundTripForTrickyNames() throws {
        let tricky = "my notes (1) 100%.md"
        let encoded = FileProviderModel.encode(tricky)
        XCTAssertFalse(encoded.contains("/"), "the encoding must not produce separators: \(encoded)")
        XCTAssertEqual(FileProviderModel.decode(encoded), tricky)

        // A literal percent sign in a name cannot collide with an
        // encoded separator.
        let literal = FileProviderModel.id("synk", "a%2Fb")
        let nested = FileProviderModel.id("synk", "a") + "/" + FileProviderModel.encode("b")
        XCTAssertNotEqual(literal, nested, "a%2Fb (literal) and a/b (nested) must not collide")
        XCTAssertEqual(FileProviderModel.decode(String(literal.split(separator: "/").last!)), "a%2Fb")
    }

    func testItemAdaptersCarryTheRightMetadata() throws {
        try makeTree()
        let items = FileProviderModel.snapshot(librariesRoot: root)
        let note = items.first { $0.id == "synk/Obsidian/note.md" }
        XCTAssertNotNil(note)
        let adapter = SynkFileProviderItem(item: note!)
        XCTAssertEqual(adapter.filename, "note.md")
        XCTAssertEqual(adapter.parentItemIdentifier.rawValue, "synk/Obsidian")
        XCTAssertEqual(adapter.documentSize, NSNumber(value: 5))
        // .md maps to the platform's markdown type (macOS 14), which is
        // what Files shows the note as — not plain text.
        XCTAssertEqual(adapter.contentType.identifier, "net.daringfireball.markdown")
        XCTAssertTrue(adapter.supportsFileCoordinatorRead)
        XCTAssertFalse(adapter.supportsFileCoordinatorWrite)

        let library = items.first { $0.id == "synk/Obsidian" }!
        let folderAdapter = SynkFileProviderItem(item: library)
        XCTAssertEqual(folderAdapter.contentType, UTType.folder,
                       "folders are identified by contentType, not isDirectory")
        XCTAssertEqual(folderAdapter.documentSize, NSNumber(value: 0))
    }

    func testLiveItemPointsAtTheRealFile() throws {
        try makeTree()
        let note = FileProviderModel.liveItem(forID: "synk/Obsidian/note.md", root: root)
        XCTAssertNotNil(note, "a live item must be found for an existing file")
        XCTAssertEqual(note?.size, 5)
        let url = FileProviderModel.url(forID: "synk/Obsidian/note.md", root: root)
        XCTAssertTrue(FileManager.default.fileExists(atPath: url.path), "the id must resolve to the real file")
        XCTAssertNil(FileProviderModel.liveItem(forID: "synk/Obsidian/missing.md", root: root))
    }

    /// The system takes control of the file fetchContents hands it and
    /// may move or delete it. That must never reach the library's own
    /// file, which the engine would scan as deleted and then delete on
    /// every paired device.
    func testFilesHandedToTheSystemAreCopies() throws {
        try makeTree()
        let temp = FileManager.default.temporaryDirectory
            .appendingPathComponent("synk-fp-handover-\(UUID().uuidString)", isDirectory: true)
        try FileManager.default.createDirectory(at: temp, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: temp) }
        let id = "synk/Obsidian/note.md"
        let original = FileProviderModel.url(forID: id, root: root)

        let handed = try XCTUnwrap(FileProviderModel.contentsForSystem(id: id, root: root, directory: temp))
        XCTAssertNotEqual(realpath(handed.url.path), realpath(original.path),
                          "the library's own file must never be handed over")
        XCTAssertEqual(realpath(handed.url.deletingLastPathComponent().path), realpath(temp.path),
                       "the copy goes in the domain's temporary folder")
        XCTAssertEqual(try String(contentsOf: handed.url, encoding: .utf8), "hello")
        XCTAssertEqual(handed.item.id, id)
        XCTAssertEqual(handed.item.name, "note.md")
        XCTAssertEqual(handed.item.size, 5)

        // What the system may do with the file it was handed.
        try FileManager.default.removeItem(at: handed.url)
        XCTAssertEqual(try String(contentsOf: original, encoding: .utf8), "hello",
                       "the library's file must outlive the copy")

        XCTAssertNil(try FileProviderModel.contentsForSystem(id: "synk/Obsidian", root: root, directory: temp),
                     "a folder has no contents to hand over")
        XCTAssertNil(try FileProviderModel.contentsForSystem(id: "synk/Obsidian/missing.md", root: root,
                                                             directory: temp))
    }

    /// The system tells that a file it already fetched has changed only by
    /// its version; without one, Files keeps showing the old content.
    func testItemVersionsFollowContent() throws {
        try makeTree()
        let id = "synk/Obsidian/note.md"
        let before = try XCTUnwrap(FileProviderModel.liveItem(forID: id, root: root))
        let again = try XCTUnwrap(FileProviderModel.liveItem(forID: id, root: root))
        XCTAssertEqual(SynkFileProviderItem(item: before).itemVersion.contentVersion,
                       SynkFileProviderItem(item: again).itemVersion.contentVersion,
                       "an unchanged file keeps its version")

        let url = FileProviderModel.url(forID: id, root: root)
        try "hello, world".write(to: url, atomically: true, encoding: .utf8)
        let after = try XCTUnwrap(FileProviderModel.liveItem(forID: id, root: root))
        XCTAssertNotEqual(SynkFileProviderItem(item: before).itemVersion.contentVersion,
                          SynkFileProviderItem(item: after).itemVersion.contentVersion)
        XCTAssertNotEqual(SynkFileProviderItem(item: before).itemVersion.metadataVersion,
                          SynkFileProviderItem(item: after).itemVersion.metadataVersion)

        var sameSize = before
        sameSize.modified = before.modified.addingTimeInterval(1)
        XCTAssertNotEqual(FileProviderModel.version(of: sameSize).content,
                          FileProviderModel.version(of: before).content,
                          "an edit that keeps the size still changes the version")
    }

    func testPairLinkParsing() {
        let link = "synk://pair?v=2&code=DEADBEEF&token=***&fp=ABCD1234&addr=192.168.1.10%3A7421"
        let parsed = PairLink(link: link)
        XCTAssertNotNil(parsed, "a well-formed link must parse")
        XCTAssertEqual(parsed?.code, "DEADBEEF")
        XCTAssertEqual(parsed?.addrs, ["192.168.1.10:7421"])
        XCTAssertNil(PairLink(link: "https://example.com"), "a plain URL is not a pairing link")
        XCTAssertNil(PairLink(link: "garbage"))
        XCTAssertNil(PairLink(link: "synk://pair?code=only-a-code"), "a link missing token/fingerprint must not parse")
    }

    // MARK: Registering the domain

    private let notFound = NSError(domain: NSFileProviderErrorDomain, code: -2001)

    func testRegisteringTriesAgainWhileTheExtensionIsNotFound() {
        let got = registration(answering: [notFound, notFound, nil], retryDelays: [0.5, 1, 2])
        XCTAssertTrue(got.finished)
        XCTAssertNil(got.error, "the third try worked")
        XCTAssertEqual(got.asked, 3)
        XCTAssertEqual(got.waited, [0.5, 1])
    }

    func testRegisteringGivesUpAfterTheLastWait() {
        let got = registration(answering: Array(repeating: notFound as Error?, count: 5), retryDelays: [1, 2])
        XCTAssertTrue(got.finished)
        XCTAssertTrue(FileProviderModel.isProviderNotFound(got.error), "it ends with the system's last answer")
        XCTAssertEqual(got.asked, 3)
        XCTAssertEqual(got.waited, [1, 2])
    }

    func testAnExistingDomainIsRegistered() {
        let exists = NSError(domain: NSCocoaErrorDomain, code: 516) // NSFileWriteFileExistsError
        let got = registration(answering: [exists], retryDelays: [1])
        XCTAssertTrue(got.finished)
        XCTAssertNil(got.error)
        XCTAssertEqual(got.asked, 1)
    }

    func testOtherErrorsEndRegisteringAtOnce() {
        let refused = NSError(domain: NSFileProviderErrorDomain, code: -1000)
        let got = registration(answering: [refused, nil], retryDelays: [1])
        XCTAssertTrue(got.finished)
        XCTAssertEqual(got.error.map { $0 as NSError }?.code, -1000)
        XCTAssertEqual(got.asked, 1)
        XCTAssertEqual(got.waited, [])
    }

    /// Registers against `answers`, in order, with a clock that doesn't
    /// wait.
    private func registration(answering answers: [Error?], retryDelays: [TimeInterval]) -> Registration {
        var answers = answers
        var got = Registration()
        FileProviderModel.registerDomain(
            retryDelays: retryDelays,
            add: { done in
                got.asked += 1
                done(answers.isEmpty ? nil : answers.removeFirst())
            },
            after: { delay, work in
                got.waited.append(delay)
                work()
            },
            completion: { error in
                got.error = error
                got.finished = true
            }
        )
        return got
    }
}

/// How registering the domain went: how it ended, how many times it
/// asked the system, and how long it waited between.
private struct Registration {
    var error: Error?
    var finished = false
    var asked = 0
    var waited: [TimeInterval] = []
}
