import XCTest
@testable import Synk

/// The app group contract (decision 0011): the iOS app, which runs the
/// engine, and the File Provider extension, which serves the view, must
/// both be entitled to the same app group, the one the shared model looks
/// up. Without the entitlement each process falls back to its own
/// sandbox, and on a device the extension would show an empty folder.
/// The simulator test of the File Provider skips itself when the group
/// container is missing, so this check reads the entitlements files the
/// targets are signed with, as xcodegen generates them, from the source tree.
final class AppGroupEntitlementTests: XCTestCase {
    private static let groupsKey = "com.apple.security.application-groups"

    /// The repository root, from this file's place in apps/tests.
    private var repositoryRoot: URL {
        URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .deletingLastPathComponent()
    }

    private func appGroups(in relativePath: String) throws -> [String] {
        let url = repositoryRoot.appendingPathComponent(relativePath)
        let data = try Data(contentsOf: url)
        let plist = try PropertyListSerialization.propertyList(from: data, format: nil)
        let entitlements = try XCTUnwrap(plist as? [String: Any], "\(relativePath) is not a dictionary")
        return entitlements[Self.groupsKey] as? [String] ?? []
    }

    func testTheAppIsEntitledToTheSharedAppGroup() throws {
        XCTAssertEqual(
            try appGroups(in: "apps/ios/Synk/Synk.entitlements"),
            [FileProviderModel.appGroup],
            "the iOS app must be entitled to the app group the engine syncs into"
        )
    }

    func testTheFileProviderIsEntitledToTheSharedAppGroup() throws {
        XCTAssertEqual(
            try appGroups(in: "apps/ios-fileprovider/SynkFileProvider.entitlements"),
            [FileProviderModel.appGroup],
            "the File Provider extension must see the app group the app syncs into"
        )
    }
}
