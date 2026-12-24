import SwiftUI

/// One library on this Mac: where it is, the devices it syncs with, the
/// versions zSynk keeps of its files, and what this Mac leaves out of it.
/// Putting a file back takes no command line (the audit's A7).
struct LibraryPane: View {
    @EnvironmentObject var model: SynkModel
    let libraryID: String
    @State private var versions: [SynkVersion] = []
    @State private var restoring: SynkVersion?
    @State private var filter = ""
    @State private var patterns = ""

    /// The most versions the list shows at once; the filter finds the rest.
    private let shownAtOnce = 500

    private var library: LibraryState? {
        model.status?.libraries.first { $0.libraryID == libraryID }
    }

    var body: some View {
        Group {
            if let library {
                Form {
                    aboutSection(library)
                    historySection
                    heldCopiesSection(library)
                    ignoreSection(library)
                    MessageLines()
                }
                .formStyle(.grouped)
                .navigationTitle(library.label)
            } else {
                Text("This library is no longer synced.")
                    .foregroundStyle(.secondary)
            }
        }
        .task(id: libraryID) { await reload() }
        .confirmationDialog("Put this version back?", isPresented: isRestoring,
                            titleVisibility: .visible, presenting: restoring) { version in
            Button("Put Back \(version.path)") {
                guard let library else { return }
                Task {
                    await model.restoreVersion(version, in: library)
                    await reload()
                }
            }
        } message: { version in
            Text("The version from \(version.at.formatted(date: .abbreviated, time: .shortened)) "
                 + "replaces what's there now, which zSynk keeps in the history too.")
        }
    }

    private var isRestoring: Binding<Bool> {
        Binding(get: { restoring != nil }, set: { if !$0 { restoring = nil } })
    }

    private func reload() async {
        await model.refresh()
        guard let library else { return }
        versions = await model.versions(of: library)
        patterns = (library.ignore ?? []).joined(separator: "\n")
    }

    private func aboutSection(_ library: LibraryState) -> some View {
        Section {
            LabeledContent("Folder") {
                Text(library.path).textSelection(.enabled)
            }
            LabeledContent("Items", value: "\(library.files)")
            LabeledContent("Syncs with") {
                LibraryDevicesMenu(library: library)
            }
            Toggle("Paused", isOn: Binding(
                get: { library.paused },
                set: { on in
                    Task {
                        if on {
                            await model.pause(library)
                        } else {
                            await model.resume(library)
                        }
                    }
                }
            ))
        }
    }

    private var historySection: some View {
        Section {
            TextField("Filter by name", text: $filter)
            let matching = versions.filter { filter.isEmpty || $0.path.localizedCaseInsensitiveContains(filter) }
            if versions.isEmpty {
                Text("No earlier versions yet. zSynk keeps one before a sync replaces or deletes a file.")
                    .foregroundStyle(.secondary)
            } else if matching.isEmpty {
                Text("No version matches.").foregroundStyle(.secondary)
            }
            ForEach(Array(matching.prefix(shownAtOnce)), id: \.listID) { version in
                HStack {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(version.path)
                        Text(detail(version))
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    Button("Put Back…") { restoring = version }
                }
            }
            if matching.count > shownAtOnce {
                Text("Showing the newest \(shownAtOnce) of \(matching.count). Filter by name to find the rest.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        } header: {
            Text("History")
        } footer: {
            Text("How much history zSynk keeps is yours to set in Settings.")
        }
    }

    private func detail(_ version: SynkVersion) -> String {
        let when = version.at.formatted(date: .abbreviated, time: .shortened)
        let size = ByteCountFormatter.string(fromByteCount: version.size, countStyle: .file)
        return "\(when) · \(version.why) · \(size)"
    }

    @ViewBuilder
    private func heldCopiesSection(_ library: LibraryState) -> some View {
        let held = versions.filter { $0.held == true }
        if !held.isEmpty {
            Section {
                Text("\(held.count) copies from mass deletes are kept beyond your history limits "
                     + "until you release them.")
                Button("Release Them") {
                    Task {
                        await model.releaseCopies(library)
                        await reload()
                    }
                }
            } header: {
                Text("Kept after mass deletes")
            }
        }
    }

    private func ignoreSection(_ library: LibraryState) -> some View {
        Section {
            TextEditor(text: $patterns)
                .font(.body.monospaced())
                .frame(minHeight: 72)
            Button("Save Patterns") {
                let list = patterns.split(whereSeparator: \.isNewline)
                    .map { $0.trimmingCharacters(in: .whitespaces) }
                    .filter { !$0.isEmpty }
                Task { await model.setIgnore(library, patterns: list) }
            }
        } header: {
            Text("Left out on this Mac")
        } footer: {
            Text("One pattern per line, like Archive/** or *.tmp. Other devices keep syncing what matches. "
                 + "Leaving a file out never deletes it, here or anywhere else.")
        }
    }
}

/// How the last action went: what failed, or what it did.
struct MessageLines: View {
    @EnvironmentObject var model: SynkModel

    var body: some View {
        if let error = model.error {
            Text(error).foregroundStyle(.red)
        } else if let notice = model.notice {
            Text(notice).foregroundStyle(.secondary)
        }
    }
}
