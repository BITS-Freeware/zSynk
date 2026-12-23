import Foundation
import FileProvider
import UniformTypeIdentifiers

/// The shared model for Synk's File Provider domain (decision 0011).
///
/// The engine syncs each library into the app group container's
/// `Documents`, and the File Provider extension exposes that folder as
/// a native Files location (On My iPhone → Synk).
///
/// The extension is the only process that talks to the File Provider
/// system: it lists folders, serves item metadata and file contents, and
/// computes changes by diffing a persisted snapshot against the live
/// tree. The app never builds File Provider items; it registers the
/// domain and signals the working set after the engine writes files,
/// and the system pulls the changes from the extension.
///
/// Everything here is plain Foundation plus the NSFileProvider item
/// adapter, so it compiles into both apps and is unit-testable on
/// macOS.
enum FileProviderModel {
    static let appGroup = "group.com.bristleconeit.zsynk"
    static let domain = NSFileProviderDomainIdentifier("synk")
    static let rootID = "synk"

    /// The domain the app registers. Files shows its display name as the
    /// location's name.
    static func fileProviderDomain() -> NSFileProviderDomain {
        NSFileProviderDomain(identifier: domain, displayName: "zSynk")
    }

    /// Asks the system to pull changes from the extension's working-set
    /// enumerator. The signal goes to the manager of the app's own domain:
    /// `NSFileProviderManager.default` is the system's default domain, not
    /// the one the app registered, so a signal there doesn't reach this
    /// extension's working set.
    static func signalWorkingSet(completion: @escaping (Error?) -> Void) {
        guard let manager = NSFileProviderManager(for: fileProviderDomain()) else {
            completion(NSError(domain: NSFileProviderErrorDomain, code: FPErrorCode.providerNotFound,
                               userInfo: [NSLocalizedDescriptionKey: Messages.notRegistered]))
            return
        }
        manager.signalEnumerator(for: .workingSet, completionHandler: completion)
    }

    // MARK: Registering the domain

    /// How long registering waits before each new try while the system
    /// can't find the extension: longer each time, about half a minute in
    /// all.
    static let registrationRetryDelays: [TimeInterval] = [0.5, 1, 2, 4, 8, 8, 8]

    /// Registers the domain through `add`, the system's
    /// `NSFileProviderManager.add`, and calls `completion` with nil once the
    /// system has it, or with the error that ended the tries.
    ///
    /// Right after the app is installed, the system may not have found the
    /// extension yet, and answers that there's no provider. While that's
    /// the answer, registering waits the next of `retryDelays`, through
    /// `after`, and tries again. Any other error ends the tries at once.
    /// The app passes the system's calls; tests pass their own.
    static func registerDomain(retryDelays: [TimeInterval],
                               add: @escaping (@escaping (Error?) -> Void) -> Void,
                               after: @escaping (TimeInterval, @escaping () -> Void) -> Void,
                               completion: @escaping (Error?) -> Void) {
        add { error in
            if FileProviderModel.isRegistered(error) {
                completion(nil)
            } else if FileProviderModel.isProviderNotFound(error), let delay = retryDelays.first {
                after(delay) {
                    FileProviderModel.registerDomain(retryDelays: Array(retryDelays.dropFirst()),
                                                     add: add, after: after, completion: completion)
                }
            } else {
                completion(error)
            }
        }
    }

    /// Whether the system's answer to registering the domain means it's
    /// registered: no error, or the error that registering a domain the
    /// system already has gives, that its disk location already exists
    /// (NSFileWriteFileExistsError).
    static func isRegistered(_ error: Error?) -> Bool {
        guard let error else { return true }
        let nsError = error as NSError
        return nsError.domain == NSCocoaErrorDomain && nsError.code == 516
    }

    /// Whether the system answered that it can't find the extension.
    static func isProviderNotFound(_ error: Error?) -> Bool {
        guard let error else { return false }
        let nsError = error as NSError
        return nsError.domain == NSFileProviderErrorDomain && nsError.code == FPErrorCode.providerNotFound
    }

    /// Where the engine syncs the libraries: the app group container's
    /// `Documents` when the group is available, otherwise the app's own
    /// `Documents` (the old Files exposure keeps working, and the File
    /// Provider simply shows nothing).
    static func librariesRoot() -> URL {
        if let group = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroup) {
            return group.appendingPathComponent("Documents", isDirectory: true)
        }
        return FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
    }

    // MARK: Item identifiers

    /// Item identifiers are path-like: `synk`, `synk/<library>`,
    /// `synk/<library>/<relative path>`. Each component is escaped so no
    /// file name can collide with the separator or with another name:
    /// `%` becomes `%25` and `/` becomes `%2F`. Every other character is
    /// kept as-is, so ordinary names (`note.md`, `2026-11-17.md`) stay
    /// readable and round-trip through `decode` unchanged.
    static func id(_ parent: String, _ name: String) -> String {
        parent + "/" + encode(name)
    }

    static func encode(_ component: String) -> String {
        var result = ""
        for char in component {
            switch char {
            case "%": result += "%25"
            case "/": result += "%2F"
            default: result.append(char)
            }
        }
        return result
    }

    static func decode(_ component: String) -> String {
        component.removingPercentEncoding ?? component
    }

    /// The file system location an item id points at.
    static func url(forID id: String, root: URL) -> URL {
        guard id != rootID else { return root }
        var url = root
        for part in id.split(separator: "/").dropFirst() {
            url = url.appendingPathComponent(decode(String(part)))
        }
        return url
    }

    /// The parent id of an item id. The root's parent is the system's
    /// root container.
    static func parentID(of id: String) -> String {
        guard id != rootID else { return NSFileProviderItemIdentifier.rootContainer.rawValue }
        return id.split(separator: "/").dropLast().joined(separator: "/")
    }

    // MARK: Snapshots and diffs

    /// One node of the synced tree.
    struct Item: Equatable, Codable {
        var id: String
        var parent: String
        var name: String
        var isDirectory: Bool
        var path: String
        var size: Int64
        var modified: Date
    }

    /// The full item tree under the libraries root. Each subdirectory of
    /// the root is a library. Hidden files are skipped: the engine keeps
    /// its own state outside the synced folders, and nothing hidden
    /// should ever surface in Files.
    static func snapshot(librariesRoot root: URL) -> [Item] {
        var items: [Item] = []
        guard let libraries = try? FileManager.default.contentsOfDirectory(
            at: root, includingPropertiesForKeys: nil, options: [.skipsHiddenFiles]
        ) else {
            return items
        }
        for library in libraries.sorted(by: { $0.lastPathComponent < $1.lastPathComponent }) {
            guard (try? library.resourceValues(forKeys: [.isDirectoryKey]))?.isDirectory == true else { continue }
            collect(at: library, parentID: rootID, into: &items)
        }
        return items
    }

    private static func collect(at url: URL, parentID: String, into items: inout [Item]) {
        items.append(makeItem(at: url, parentID: parentID))
        let item = items[items.count - 1]
        guard item.isDirectory,
              let entries = try? FileManager.default.contentsOfDirectory(
                  at: url, includingPropertiesForKeys: nil, options: [.skipsHiddenFiles]
              )
        else { return }
        for entry in entries.sorted(by: { $0.lastPathComponent < $1.lastPathComponent }) {
            collect(at: entry, parentID: item.id, into: &items)
        }
    }

    /// The item for one file system entry.
    static func makeItem(at url: URL, parentID: String) -> Item {
        let values = try? url.resourceValues(forKeys: [.isDirectoryKey, .fileSizeKey, .contentModificationDateKey])
        return Item(
            id: id(parentID, url.lastPathComponent),
            parent: parentID,
            name: url.lastPathComponent,
            isDirectory: values?.isDirectory ?? false,
            path: url.path,
            size: Int64(values?.fileSize ?? 0),
            modified: values?.contentModificationDate ?? Date(timeIntervalSince1970: 0)
        )
    }

    /// The domain's root item: the "zSynk" folder that holds the
    /// libraries. Its parent is the system's root container.
    static func rootItem(root: URL) -> Item {
        let modified = (try? root.resourceValues(forKeys: [.contentModificationDateKey]))?.contentModificationDate
            ?? Date(timeIntervalSince1970: 0)
        return Item(id: rootID,
                    parent: NSFileProviderItemIdentifier.rootContainer.rawValue,
                    name: "zSynk",
                    isDirectory: true,
                    path: root.path,
                    size: 0,
                    modified: modified)
    }

    /// The item for one id, read from the live file system. nil when
    /// the path does not exist.
    static func liveItem(forID id: String, root: URL) -> Item? {
        let url = url(forID: id, root: root)
        var isDirectory: ObjCBool = false
        guard FileManager.default.fileExists(atPath: url.path, isDirectory: &isDirectory) else { return nil }
        return makeItem(at: url, parentID: parentID(of: id))
    }

    // MARK: Contents

    /// The file the extension hands the system for item `id`, with the
    /// item as of that file; nil when the id names no file.
    ///
    /// The system takes complete control of the file `fetchContents`
    /// returns: it may move or delete it. So the file is a copy in
    /// `directory`, the domain's temporary folder, and never the
    /// library's own file, which the engine would otherwise scan as
    /// deleted and then delete on every paired device. On APFS the copy
    /// is a clone, which takes no space until one side changes.
    static func contentsForSystem(id: String, root: URL, directory: URL) throws -> (url: URL, item: Item)? {
        guard let item = liveItem(forID: id, root: root), !item.isDirectory else { return nil }
        let copy = directory.appendingPathComponent(UUID().uuidString, isDirectory: false)
        try FileManager.default.copyItem(at: url(forID: id, root: root), to: copy)
        do {
            // Describe the bytes handed over, which may be newer than the
            // ones liveItem saw.
            let values = try copy.resourceValues(forKeys: [.fileSizeKey, .contentModificationDateKey])
            var handed = item
            handed.size = Int64(values.fileSize ?? 0)
            handed.modified = values.contentModificationDate ?? item.modified
            return (copy, handed)
        } catch {
            try? FileManager.default.removeItem(at: copy)
            throw error
        }
    }

    /// The versions the system compares to tell whether what it holds of
    /// an item is current. A file's content is taken to change whenever
    /// its size or modification time does, the same test `diff` uses.
    static func version(of item: Item) -> (content: Data, metadata: Data) {
        let stamp = "\(item.size):\(item.modified.timeIntervalSince1970.bitPattern)"
        return (Data(stamp.utf8), Data((item.name + "/" + stamp).utf8))
    }

    /// What changed between two snapshots, by item id. A rename shows up
    /// as a remove plus an insert (v1).
    struct Diff {
        var inserted: [Item] = []
        var updated: [Item] = []
        var removed: [String] = []
        var isEmpty: Bool { inserted.isEmpty && updated.isEmpty && removed.isEmpty }
    }

    static func diff(old: [Item], new: [Item]) -> Diff {
        var diff = Diff()
        let oldByID = Dictionary(uniqueKeysWithValues: old.map { ($0.id, $0) })
        let newByID = Dictionary(uniqueKeysWithValues: new.map { ($0.id, $0) })
        for (id, item) in newByID where oldByID[id] == nil {
            diff.inserted.append(item)
        }
        for (id, item) in newByID {
            guard let oldItem = oldByID[id] else { continue }
            // A file changes when its size or mtime changes. A directory
            // does not: macOS bumps a folder's mtime whenever a child is
            // created or removed, and re-upserting the parent folder for
            // every child edit would churn the working set for no
            // user-visible change. A directory is updated only when its
            // kind flips (a file took the folder's id or vice versa).
            if oldItem.isDirectory != item.isDirectory ||
                (!item.isDirectory &&
                 (oldItem.size != item.size || oldItem.modified != item.modified)) {
                diff.updated.append(item)
            }
        }
        for (id, _) in oldByID where newByID[id] == nil {
            diff.removed.append(id)
        }
        diff.inserted.sort { $0.id < $1.id }
        diff.updated.sort { $0.id < $1.id }
        diff.removed.sort()
        return diff
    }

    /// What the extension reports to the system for a diff: the items to
    /// insert or update (full metadata) and the ids to remove.
    struct ChangeReport {
        var upserted: [NSFileProviderItem] = []
        var removed: [NSFileProviderItemIdentifier] = []
        var isEmpty: Bool { upserted.isEmpty && removed.isEmpty }
    }

    static func report(old: [Item], new: [Item]) -> ChangeReport {
        let diff = diff(old: old, new: new)
        var report = ChangeReport()
        report.upserted = (diff.inserted + diff.updated).map(SynkFileProviderItem.init)
        report.removed = diff.removed.map { NSFileProviderItemIdentifier($0) }
        return report
    }

    // MARK: Snapshot persistence

    /// Where the extension keeps the snapshot it last reported. It lives
    /// next to the libraries in the app group container, so only the
    /// extension (which owns it) and the app (which can see the group)
    /// can reach it.
    static func stateFileURL() -> URL {
        if let group = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: appGroup) {
            return group.appendingPathComponent("fp-state.json")
        }
        return FileManager.default.urls(for: .documentDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("fp-state.json")
    }

    static func saveSnapshot(_ items: [Item], to url: URL) throws {
        try JSONEncoder().encode(items).write(to: url, options: .atomic)
    }

    static func loadSnapshot(from url: URL) -> [Item] {
        guard let data = try? Data(contentsOf: url) else { return [] }
        return (try? JSONDecoder().decode([Item].self, from: data)) ?? []
    }

    /// A fresh sync anchor. The anchor is opaque to the system; the
    /// extension always diffs against its persisted snapshot, so the
    /// anchor only needs to be distinct between calls.
    static func anchorNow() -> NSFileProviderSyncAnchor {
        NSFileProviderSyncAnchor(Data(String(Int(Date().timeIntervalSince1970 * 1000)).utf8))
    }

    // MARK: Errors

    /// The messages the read-only domain shows when someone tries to
    /// change a library from Files.
    private enum Messages {
        static let readOnly =
            "zSynk libraries are managed by the zSynk app and can't be changed from Files."
        static let deletionRejected =
            "zSynk libraries are managed by the zSynk app and can't be removed from Files."
        static let handover =
            "zSynk couldn't prepare this file for Files. Try again in a moment."
        static let notRegistered =
            "zSynk's location in Files isn't set up yet. Open the zSynk app to set it up."
    }

    /// The File Provider error codes (NSFileProviderErrorDomain). The
    /// SDK's NS_ERROR_ENUM does not import a usable Swift type, so the
    /// raw values are named here.
    private enum FPErrorCode {
        static let noSuchItem = -1005
        static let deletionRejected = -1006
        static let cannotSynchronize = -2005
        static let providerNotFound = -2001
    }

    static func notFoundError(_ id: NSFileProviderItemIdentifier) -> NSError {
        NSError(domain: NSFileProviderErrorDomain, code: FPErrorCode.noSuchItem,
                userInfo: [NSLocalizedDescriptionKey: "The item no longer exists in zSynk."])
    }

    /// The domain is a read-only view of the engine's libraries, so the
    /// extension refuses every write. `NSFileProviderErrorCannotSynchronize`
    /// tells the system not to retry until the extension or the item
    /// changes, which is exactly what a read-only domain wants.
    static func readOnlyError() -> NSError {
        NSError(domain: NSFileProviderErrorDomain, code: FPErrorCode.cannotSynchronize,
                userInfo: [NSLocalizedDescriptionKey: Messages.readOnly])
    }

    /// fetchContents couldn't make the copy it hands the system. The
    /// library's own file is never handed over instead.
    static func handoverError() -> NSError {
        NSError(domain: NSFileProviderErrorDomain, code: FPErrorCode.cannotSynchronize,
                userInfo: [NSLocalizedDescriptionKey: Messages.handover])
    }

    static func deletionRejectedError() -> NSError {
        NSError(domain: NSFileProviderErrorDomain, code: FPErrorCode.deletionRejected,
                userInfo: [NSLocalizedDescriptionKey: Messages.deletionRejected])
    }
}

/// The NSFileProviderItem adapter. Directories are flagged with
/// `contentType == .folder`; the system materializes file contents
/// through the extension's `fetchContents`, which hands it a copy of
/// the file in the app group container (`contentsForSystem`).
final class SynkFileProviderItem: NSObject, NSFileProviderItem {
    let itemIdentifier: NSFileProviderItemIdentifier
    let parentItemIdentifier: NSFileProviderItemIdentifier
    let filename: String
    let contentType: UTType
    let contentModificationDate: Date?
    let documentSize: NSNumber?
    /// Without a version, the system can't tell that a file it already
    /// fetched changed, and Files keeps showing the old content.
    let itemVersion: NSFileProviderItemVersion

    /// The domain is a read-only view of the engine's libraries: the
    /// system may read file contents but never write them.
    var supportsFileCoordinatorRead: Bool { true }
    var supportsFileCoordinatorWrite: Bool { false }

    init(item: FileProviderModel.Item) {
        itemIdentifier = NSFileProviderItemIdentifier(item.id)
        parentItemIdentifier = NSFileProviderItemIdentifier(item.parent)
        filename = item.name
        if item.isDirectory {
            contentType = .folder
        } else {
            let ext = (item.name as NSString).pathExtension
            contentType = UTType(filenameExtension: ext) ?? .data
        }
        contentModificationDate = item.modified
        documentSize = NSNumber(value: item.isDirectory ? 0 : item.size)
        let version = FileProviderModel.version(of: item)
        itemVersion = NSFileProviderItemVersion(contentVersion: version.content, metadataVersion: version.metadata)
    }
}
