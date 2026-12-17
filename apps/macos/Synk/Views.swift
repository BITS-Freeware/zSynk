import SwiftUI

struct RootView: View {
    @EnvironmentObject var model: SynkModel

    var body: some View {
        Group {
            if let unlock = model.unlock {
                UnlockView(state: unlock)
            } else if model.showOnboarding {
                OnboardingView()
            } else {
                NavigationSplitView {
                    List {
                        NavigationLink("Status") { StatusPane() }
                        NavigationLink("Apps") { AppsPane() }
                        NavigationLink("Devices") { DevicesPane() }
                        if hasConflicts {
                            NavigationLink("Conflicts") { ConflictCenter() }
                        }
                        if let libraries = model.status?.libraries, !libraries.isEmpty {
                            Section("Libraries") {
                                ForEach(libraries) { library in
                                    NavigationLink(library.label) { LibraryPane(libraryID: library.libraryID) }
                                }
                            }
                        }
                        Divider()
                        NavigationLink("Settings") { SettingsPane() }
                    }
                    .navigationTitle("zSynk")
                    .listStyle(.sidebar)
                } detail: {
                    StatusPane()
                }
            }
        }
        .task { await model.refresh() }
    }

    private var hasConflicts: Bool {
        guard let s = model.status else { return false }
        return s.libraries.contains { !($0.heldDeletes?.isEmpty ?? true) }
    }
}

struct StatusPane: View {
    @EnvironmentObject var model: SynkModel

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Your documents, on every device.")
                .font(.largeTitle.weight(.semibold))
            if let s = model.status {
                Label(s.name, systemImage: "desktopcomputer")
                    .font(.title2)
                Text(s.deviceId)
                    .font(.system(.body, design: .monospaced))
                    .foregroundStyle(.secondary)
                if s.libraries.isEmpty {
                    Text("Nothing is syncing yet. Pick the apps you actually write in.")
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(s.libraries) { lib in
                        HStack {
                            Image(systemName: "checkmark.circle.fill").foregroundStyle(.green)
                            VStack(alignment: .leading) {
                                Text(lib.label).font(.headline)
                                Text("\(lib.files) items · \(lib.path)")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                LibraryDevicesMenu(library: lib)
                            }
                        }
                    }
                }
            } else {
                Text(model.error ?? "Starting…")
            }
            Spacer()
        }
        .padding(28)
    }
}

struct AppsPane: View {
    @EnvironmentObject var model: SynkModel
    @State private var configState: ConfigState?
    @State private var presentingImporter = false

    var body: some View {
        ScrollView {
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 220))], spacing: 16) {
                ForEach(model.discovered) { app in
                    AppCard(discovered: app, configState: $configState, presentingImporter: $presentingImporter)
                }
            }
            .padding()
        }
        .navigationTitle("What should we keep in sync?")
        .fileImporter(
            isPresented: $presentingImporter,
            allowedContentTypes: [.folder],
            allowsMultipleSelection: false
        ) { result in
            if case .success(let urls) = result,
               let url = urls.first,
               var cfg = configState {
                cfg.localPath = url.path
                configState = cfg
                Task { await model.enable(cfg.preset, path: cfg.localPath) }
                configState = nil
            } else {
                configState = nil
            }
        }
    }
}

/// Holds the state for configuring a discovered app with a local path.
struct ConfigState: Identifiable {
    let id = UUID()
    let preset: Preset
    var localPath: String?
}

struct DevicesPane: View {
    @EnvironmentObject var model: SynkModel
    @State private var unpairing: SynkPeer?

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Add a Mac or iPhone")
                .font(.title)
            Text("On the other device, tap Add device and scan this code — or type it.")
                .foregroundStyle(.secondary)
            Text("That's the entire pairing process.")
                .foregroundStyle(.secondary)
            if let pair = model.pair {
                Text(pair.code)
                    .font(.system(size: 40, weight: .bold, design: .monospaced))
                Text("Token \(pair.token)")
                    .font(.caption.monospaced())
                    .textSelection(.enabled)
            }
            Button("Show a pairing code") {
                Task { await model.offerPair() }
            }
            .buttonStyle(.borderedProminent)
            if let s = model.status {
                ForEach(s.peers) { p in
                    HStack {
                        Label(p.name, systemImage: "iphone")
                        Spacer()
                        PeerLibrariesMenu(peer: p)
                        Button("Unpair…") { unpairing = p }
                    }
                }
            }
            MessageLines()
            Spacer()
        }
        .padding(28)
        .confirmationDialog("Unpair this device?", isPresented: isUnpairing,
                            titleVisibility: .visible, presenting: unpairing) { peer in
            Button("Unpair \(peer.name)", role: .destructive) {
                Task { await model.unpair(peer) }
            }
        } message: { _ in
            Text("Nothing syncs with it any more, and it can't connect until you pair again. No files are removed.")
        }
    }

    private var isUnpairing: Binding<Bool> {
        Binding(get: { unpairing != nil }, set: { if !$0 { unpairing = nil } })
    }
}

struct MenuStatus: View {
    @EnvironmentObject var model: SynkModel

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("zSynk").font(.headline)
            if model.unlock != nil {
                Text("Waiting for your encryption passphrase")
            } else if let s = model.status {
                Text(s.libraries.isEmpty ? "Pick apps to sync"
                    : "\(s.libraries.count) libraries · \(s.peers.count) devices")
            } else {
                Text("Engine idle")
            }
            Button("Refresh") { Task { await model.refresh() } }
        }
        .padding()
        .frame(width: 280)
        .task { await model.refresh() }
    }
}

/// The devices a library syncs with, and a menu to pick them. A library
/// syncs with no device until the user picks some (decision 0026).
struct LibraryDevicesMenu: View {
    @EnvironmentObject var model: SynkModel
    let library: LibraryState

    var body: some View {
        let peers = model.status?.peers ?? []
        Menu {
            if peers.isEmpty {
                Text("Pair a device first")
            }
            ForEach(peers) { peer in
                Toggle(peer.name, isOn: Binding(
                    get: { model.syncs(library, with: peer) },
                    set: { on in Task { await model.setSyncs(library, with: peer, on) } }
                ))
            }
        } label: {
            Text(summary(peers))
        }
        .menuStyle(.button)
        .buttonStyle(.borderless)
        .fixedSize()
        .font(.caption)
    }

    private func summary(_ peers: [SynkPeer]) -> String {
        let names = peers.filter { model.syncs(library, with: $0) }.map(\.name)
        return names.isEmpty ? "Syncs with no device yet. Pick devices"
            : "Syncs with " + names.formatted(.list(type: .and))
    }
}

/// The libraries a paired device syncs, and a menu to pick them. A newly
/// paired device syncs nothing until the user picks libraries for it.
struct PeerLibrariesMenu: View {
    @EnvironmentObject var model: SynkModel
    let peer: SynkPeer

    var body: some View {
        let libraries = model.status?.libraries ?? []
        Menu {
            if libraries.isEmpty {
                Text("Add a library first")
            }
            ForEach(libraries) { library in
                Toggle(library.label, isOn: Binding(
                    get: { model.syncs(library, with: peer) },
                    set: { on in Task { await model.setSyncs(library, with: peer, on) } }
                ))
            }
        } label: {
            let count = libraries.filter { model.syncs($0, with: peer) }.count
            Text(count == 0 ? "Syncs no library yet. Pick libraries" : "Syncs \(count) of \(libraries.count) libraries")
        }
        .menuStyle(.button)
        .buttonStyle(.borderless)
        .fixedSize()
    }
}
