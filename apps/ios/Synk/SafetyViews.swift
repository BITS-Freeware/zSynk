import SwiftUI

// The engine's safety controls on the phone (the audit's A3): the deletes
// a library holds, the versions the vault keeps, the copies mass deletes
// left, unpairing, the relay, and how much history to keep. Encryption at
// rest stays a Mac setting.

/// One library: its held deletes and its history.
struct LibraryView: View {
    @EnvironmentObject var model: SynkModel
    let libraryID: String
    @State private var versions: [SynkVersion] = []
    @State private var restoring: SynkVersion?

    private var library: LibraryState? {
        model.status?.libraries.first { $0.id == libraryID }
    }

    var body: some View {
        List {
            if let library {
                devicesSection(library)
                HeldDeletesSection(library: library)
                historySection
                heldCopiesSection(library)
            } else {
                Text("This library is no longer synced.").foregroundStyle(.secondary)
            }
            if let message = model.libraryMessage {
                Section { Text(message).font(.caption) }
            }
        }
        .navigationTitle(library?.label ?? "Library")
        .task { await reload() }
        .refreshable { await reload() }
        .confirmationDialog("Put this version back?", isPresented: isRestoring,
                            titleVisibility: .visible, presenting: restoring) { version in
            Button("Put back \(version.path)") {
                guard let library else { return }
                Task {
                    await model.restoreVersion(version, in: library)
                    await reload()
                }
            }
        } message: { _ in
            Text("What's there now is kept in the history too.")
        }
    }

    private var isRestoring: Binding<Bool> {
        Binding(get: { restoring != nil }, set: { if !$0 { restoring = nil } })
    }

    private func reload() async {
        await model.refresh()
        guard let library else { return }
        versions = await model.versions(of: library)
    }

    /// The devices the library syncs with. It syncs with none until the
    /// user picks some (decision 0026).
    private func devicesSection(_ library: LibraryState) -> some View {
        Section {
            let peers = model.status?.peers ?? []
            if peers.isEmpty {
                Text("Pair with a Mac first.").font(.caption).foregroundStyle(.secondary)
            }
            ForEach(peers) { peer in
                Toggle(peer.name, isOn: Binding(
                    get: { model.syncs(library, with: peer) },
                    set: { on in Task { await model.setSyncs(library, with: peer, on) } }
                ))
            }
        } header: {
            Text("Syncs with")
        } footer: {
            Text("This library syncs only with the devices you pick. Pick it on the other device too.")
        }
    }

    private var historySection: some View {
        Section {
            if versions.isEmpty {
                Text("No earlier versions yet. zSynk keeps one before a sync replaces or deletes a file.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            ForEach(versions, id: \.listID) { version in
                Button {
                    restoring = version
                } label: {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(version.path)
                        Text("\(version.at.formatted(date: .abbreviated, time: .shortened)) · \(version.why)")
                            .font(.caption2).foregroundStyle(.secondary)
                    }
                }
            }
        } header: {
            Text("History")
        } footer: {
            Text("Tap a version to put it back.")
        }
    }

    @ViewBuilder
    private func heldCopiesSection(_ library: LibraryState) -> some View {
        let held = versions.filter { $0.held == true }
        if !held.isEmpty {
            Section {
                Text("\(held.count) copies from mass deletes are kept beyond your history limits "
                     + "until you release them.")
                    .font(.caption)
                Button("Release them") {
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
}

/// The deletes a library holds until the user confirms or restores them.
/// The files are still in place while they're held.
struct HeldDeletesSection: View {
    @EnvironmentObject var model: SynkModel
    let library: LibraryState
    @State private var confirming = false

    private static let shown = 50

    var body: some View {
        if let held = library.heldDeletes, !held.isEmpty {
            Section {
                Text("zSynk is holding \(held.count) deletes until you decide. The files are still here.")
                    .font(.caption)
                ForEach(held.prefix(Self.shown), id: \.self) { path in
                    Text(path).font(.caption2)
                }
                if held.count > Self.shown {
                    Text("and \(held.count - Self.shown) more").font(.caption2).foregroundStyle(.secondary)
                }
                Button("Keep the files") {
                    Task { await model.restoreDeletes(library) }
                }
                Button("Delete them", role: .destructive) {
                    confirming = true
                }
            } header: {
                Text("Held deletes")
            }
            .confirmationDialog("Delete \(held.count) files?", isPresented: $confirming,
                                titleVisibility: .visible) {
                Button("Delete \(held.count) files", role: .destructive) {
                    Task { await model.confirmDeletes(library, shown: held) }
                }
            }
        }
    }
}

/// The paired devices, each of which can be unpaired.
struct PeersSection: View {
    @EnvironmentObject var model: SynkModel
    @State private var unpairing: SynkPeer?

    var body: some View {
        Section("Paired devices") {
            if let peers = model.status?.peers, !peers.isEmpty {
                ForEach(peers) { peer in
                    Label(peer.name, systemImage: "laptopcomputer.and.iphone")
                        .swipeActions(edge: .trailing) {
                            Button("Unpair", role: .destructive) { unpairing = peer }
                        }
                }
            } else {
                Text("No devices yet. Pair with a Mac below.")
                    .foregroundStyle(.secondary)
            }
        }
        .confirmationDialog("Unpair this device?", isPresented: isUnpairing,
                            titleVisibility: .visible, presenting: unpairing) { peer in
            Button("Unpair \(peer.name)", role: .destructive) {
                Task { await model.unpair(peer) }
            }
        } message: { _ in
            Text("Nothing is synced with it any more. No files are removed.")
        }
    }

    private var isUnpairing: Binding<Bool> {
        Binding(get: { unpairing != nil }, set: { if !$0 { unpairing = nil } })
    }
}

/// The device's name, the relay, and how much history to keep.
struct SettingsView: View {
    @EnvironmentObject var model: SynkModel
    @State private var name = ""
    @State private var relay = ""
    @State private var keepVersions = 0
    @State private var maxAgeDays = 0
    @State private var gigabytes = 0.0

    var body: some View {
        Form {
            Section("This device") {
                TextField("Name", text: $name)
                Button("Save the name") {
                    Task { await model.setDeviceName(name) }
                }
                .disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
            }
            Section {
                TextField("wss://relay.example.com", text: $relay)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.URL)
                Button("Save the relay") {
                    Task { await model.setRelay(relay) }
                }
            } header: {
                Text("Relay")
            } footer: {
                Text("Used when a paired device isn't on this network. Leave it empty for none.")
            }
            historySection
            if let message = model.settingsMessage {
                Section { Text(message).font(.caption) }
            }
        }
        .navigationTitle("Settings")
        .onAppear(perform: load)
    }

    private var historySection: some View {
        Section {
            Stepper(keepVersions == 0 ? "Every version of each file" : "\(keepVersions) versions of each file",
                    value: $keepVersions, in: 0...10_000)
            Stepper(maxAgeDays == 0 ? "However old" : "For \(maxAgeDays) days",
                    value: $maxAgeDays, in: 0...36_500)
            HStack {
                Text("Up to")
                TextField("GB", value: $gigabytes, format: .number)
                    .keyboardType(.decimalPad)
                    .multilineTextAlignment(.trailing)
                Text("GB")
            }
            Button("Save the history limits") {
                let bytes = Int64((max(gigabytes, 0) * 1_000_000_000).rounded())
                Task {
                    await model.setVaultLimits(VaultLimits(keepVersions: keepVersions,
                                                           maxAgeDays: maxAgeDays,
                                                           maxBytes: bytes))
                }
            }
        } header: {
            Text("History")
        } footer: {
            Text("How much history to keep is yours to choose. In each limit, 0 is no limit. "
                 + "No limit removes a file's last copy.")
        }
    }

    private func load() {
        guard let status = model.status else { return }
        name = status.name
        relay = status.relay ?? ""
        if let limits = status.vault?.limits {
            keepVersions = limits.keepVersions
            maxAgeDays = limits.maxAgeDays
            gigabytes = (Double(limits.maxBytes) / 10_000_000).rounded() / 100
        }
    }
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
