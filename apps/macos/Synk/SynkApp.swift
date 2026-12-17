import ServiceManagement
import SwiftUI

@main
struct SynkApp: App {
    @StateObject private var model = SynkModel()

    var body: some Scene {
        WindowGroup {
            RootView()
                .environmentObject(model)
                .frame(minWidth: 720, minHeight: 520)
                .task { await model.start() }
        }
        .windowStyle(.hiddenTitleBar)

        MenuBarExtra("zSynk", systemImage: "arrow.triangle.2.circlepath") {
            MenuStatus()
                .environmentObject(model)
        }
        .menuBarExtraStyle(.window)
    }
}

/// Why the daemon waits for the encryption passphrase, and whether the
/// keychain holds one that didn't work.
struct UnlockState: Equatable {
    var message: String?
    var hasSaved: Bool
}

@MainActor
final class SynkModel: NSObject, ObservableObject {
    @Published var status: SynkStatus?
    @Published var presets: [Preset] = []
    @Published var discovered: [DiscoveredApp] = []
    @Published var pair: PairOffer?
    @Published var error: String?
    @Published var daemonUp = false
    @Published var loginEnabled = false
    /// What happened most recently, newest first, from the event stream.
    @Published var events: [SynkEvent] = []
    @Published var showOnboarding = false
    /// Set while the daemon waits for the encryption passphrase.
    @Published var unlock: UnlockState?
    /// What the last action did, when it worked.
    @Published var notice: String?

    let daemon = Daemon()
    private(set) var client: SynkClient?
    private var eventsTask: Task<Void, Never>?

    /// Where this Mac keeps the encryption passphrase (decision 0029).
    var savedPassphrase: VaultPassphrase {
        VaultPassphrase(dataDirectory: daemon.dataDirectory)
    }

    /// Brings the daemon up and starts following what it reports. Does
    /// nothing while running under XCTest: tests manage their own daemons,
    /// and the app must not touch anyone's real data folder from a test.
    /// When the versions are encrypted, the daemon starts with the
    /// passphrase from the keychain, or waits for the user to type it.
    func start() async {
        guard ProcessInfo.processInfo.environment["XCTestConfigurationFilePath"] == nil else {
            return
        }
        if let client = await daemon.running() {
            await connected(client)
            return
        }
        var saved: String?
        do {
            saved = try savedPassphrase.read()
        } catch {
            self.error = error.localizedDescription
        }
        if saved == nil && daemon.vaultEncrypted {
            daemonUp = false
            unlock = UnlockState(message: nil, hasSaved: false)
            return
        }
        await launch(passphrase: saved, saving: false)
    }

    /// Starts the daemon with the passphrase the user typed, and keeps it
    /// in the keychain once it has opened the versions.
    func unlock(with typed: String) async {
        let passphrase = typed.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !passphrase.isEmpty else { return }
        await launch(passphrase: passphrase, saving: true)
    }

    /// Removes the saved passphrase, for a data folder whose encryption
    /// was turned off with the synk command, and starts again.
    func forgetSavedPassphrase() async {
        do {
            try savedPassphrase.forget()
        } catch {
            unlock?.message = error.localizedDescription
            return
        }
        unlock = nil
        await start()
    }

    private func launch(passphrase: String?, saving: Bool) async {
        do {
            let client = try await daemon.startIfNeeded(passphrase: passphrase)
            unlock = nil
            await connected(client)
            if saving, let passphrase {
                do {
                    try savedPassphrase.save(passphrase)
                } catch {
                    self.error = "zSynk is running, but the keychain didn't keep the passphrase, "
                        + "so you'll be asked for it again. \(error.localizedDescription)"
                }
            }
        } catch let exit as DaemonExit where exit.vaultLocked || exit.vaultNotEncrypted {
            daemonUp = false
            let hasSaved = (try? savedPassphrase.read()) != nil
            unlock = UnlockState(message: exit.localizedDescription, hasSaved: hasSaved)
        } catch {
            daemonUp = false
            self.error = error.localizedDescription
        }
    }

    private func connected(_ client: SynkClient) async {
        self.client = client
        daemonUp = true
        error = nil
        await refresh()
        followEvents(client)
    }

    private func followEvents(_ client: SynkClient) {
        eventsTask?.cancel()
        eventsTask = Task {
            do {
                for try await event in client.events() {
                    if Task.isCancelled { return }
                    events.insert(event, at: 0)
                    if events.count > 100 {
                        events.removeLast(events.count - 100)
                    }
                    await refresh()
                }
            } catch is CancellationError {
            } catch {
                // The daemon stopped; the next refresh says so.
                daemonUp = false
            }
        }
    }

    func refresh() async {
        guard let client else {
            if unlock == nil {
                await start()
            }
            return
        }
        do {
            status = try await client.status()
            let cat = try await client.catalog()
            presets = cat.catalog
            discovered = cat.discovered
            daemonUp = true
            error = nil
            // Show onboarding if there are no libraries
            showOnboarding = status?.libraries.isEmpty ?? true
            loginEnabled = SMAppService.mainApp.status == .enabled
        } catch {
            daemonUp = false
            self.error = error.localizedDescription
        }
    }

    /// Enables a preset. `path` is where the app's files live: given for
    /// in-place presets, or when the person picked a folder.
    func enable(_ preset: Preset, path: String? = nil) async {
        guard let client else { return }
        do {
            _ = try await client.enable(preset: preset.id, path: path, label: nil, id: nil)
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    func offerPair() async {
        guard let client else { return }
        do {
            pair = try await client.startPair()
        } catch {
            self.error = error.localizedDescription
        }
    }

    func setName(_ name: String) async throws -> String {
        guard let client else {
            throw NSError(
                domain: "SynkModel", code: 1,
                userInfo: [NSLocalizedDescriptionKey: "Client not available"])
        }
        return try await client.setName(name)
    }

    /// Joins a device by reading its synk://pair link, from a QR or pasted.
    func join(link: String) async {
        guard let client else { return }
        guard let parsed = PairLink(link: link) else {
            error = "That isn't a zSynk pairing code."
            return
        }
        do {
            try await client.joinPair(parsed)
            pair = nil
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    /// Whether a library syncs with a device. A library syncs only with
    /// the devices the user picks (decision 0026).
    func syncs(_ library: LibraryState, with peer: SynkPeer) -> Bool {
        library.devices.contains { $0.deviceId == peer.deviceId }
    }

    /// Turns syncing a library with one device on or off.
    func setSyncs(_ library: LibraryState, with peer: SynkPeer, _ on: Bool) async {
        guard let client else { return }
        var devices = library.devices.map(\.deviceId).filter { $0 != peer.deviceId }
        if on {
            devices.append(peer.deviceId)
        }
        do {
            _ = try await client.share(libraryID: library.libraryID, devices: devices)
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    func pause(_ library: LibraryState) async {
        guard let client else { return }
        do {
            _ = try await client.pause(libraryID: library.libraryID)
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    func resume(_ library: LibraryState) async {
        guard let client else { return }
        do {
            _ = try await client.resume(libraryID: library.libraryID)
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    func restoreDeletes(_ libraryID: String) async {
        guard let client else { return }
        do {
            _ = try await client.restoreDeletes(libraryID: libraryID)
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    func confirmDeletes(_ libraryID: String, paths: [String]) async {
        guard let client else { return }
        do {
            _ = try await client.confirmDeletes(libraryID: libraryID, paths: paths)
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    /// Registers the app, which runs the engine, to open at login, or
    /// stops it. The app registers itself with the system; the daemon has
    /// no login item of its own (the audit's A6).
    func toggleLogin(_ enable: Bool) {
        let app = SMAppService.mainApp
        do {
            if enable {
                try app.register()
            } else {
                try app.unregister()
            }
            error = nil
        } catch {
            self.error = error.localizedDescription
        }
        if app.status == .requiresApproval {
            error = "Allow zSynk under Login Items in System Settings to open it at login."
            SMAppService.openSystemSettingsLoginItems()
        }
        loginEnabled = app.status == .enabled
    }

    // MARK: - Bonjour Discovery

    private var bonjourBrowser: NetServiceBrowser?
    private var bonjourAdvertiser: NetService?
    private var bonjourDiscoveryHandler: (([DiscoveredDevice]) -> Void)?

    func startBonjourDiscovery(_ handler: @escaping ([DiscoveredDevice]) -> Void) {
        bonjourDiscoveryHandler = handler

        guard let client else { return }

        // Advertise this device with its ID and address
        Task {
            do {
                let status = try await client.status()
                let deviceID = status.deviceId
                let listenAddr = status.listen ?? "0.0.0.0:0"
                let port = Int32(listenAddr.split(separator: ":").last ?? "0") ?? 0

                bonjourAdvertiser = NetService(
                    domain: "local.",
                    type: "_synk._tcp.",
                    name: "Synk-\(deviceID)",
                    port: port)
                bonjourAdvertiser?.delegate = self
                bonjourAdvertiser?.publish()
            } catch {
                // If we can't get status, advertise with a placeholder
                bonjourAdvertiser = NetService(domain: "local.", type: "_synk._tcp.", name: "Synk", port: 0)
                bonjourAdvertiser?.delegate = self
                bonjourAdvertiser?.publish()
            }
        }

        // Browse for other devices
        bonjourBrowser = NetServiceBrowser()
        bonjourBrowser?.delegate = self
        bonjourBrowser?.searchForServices(ofType: "_synk._tcp.", inDomain: "local.")
    }

    func pairWithDevice(_ deviceID: String, address: String) async {
        guard let client else { return }
        do {
            try await client.pairWithDeviceID(deviceID, address: address)
            await refresh()
        } catch {
            self.error = error.localizedDescription
        }
    }

    func stopBonjourDiscovery() {
        bonjourBrowser?.stop()
        bonjourAdvertiser?.stop()
        bonjourBrowser = nil
        bonjourAdvertiser = nil
    }
}

// MARK: - NetServiceBrowserDelegate

extension SynkModel: NetServiceBrowserDelegate {
    func netServiceBrowser(
        _ browser: NetServiceBrowser,
        didFind service: NetService,
        moreComing _: Bool
    ) {
        // Resolve the service synchronously
        _ = service.resolve(withTimeout: 5)
        guard let addresses = service.addresses,
              let address = addresses.first?.description else { return }
        // Use service name as device ID for now (TXT record handling is a follow-up)
        let deviceID = service.name.components(separatedBy: " ").first ?? "unknown"
        let name = service.name.hasPrefix("Synk") ? "zSynk" : service.name
        let discovered = DiscoveredDevice(id: service.name, name: name, deviceID: deviceID, address: address)
        Task { @MainActor in
            bonjourDiscoveryHandler?([discovered])
        }
    }

    func netServiceBrowser(
        _ browser: NetServiceBrowser,
        didRemove service: NetService,
        moreComing _: Bool
    ) {
        // Device disappeared
    }

    func netServiceBrowserDidStopSearch(_ browser: NetServiceBrowser) {
        // Search stopped
    }
}

// MARK: - NetServiceDelegate

extension SynkModel: NetServiceDelegate {
    func netServiceDidPublish(_ service: NetService) {
        // Service is now advertising
    }

    func netService(_ service: NetService, didNotPublish _: [String: Any]) {
        // Failed to advertise
    }
}
