import SwiftUI

/// This Mac's name, opening at login, the relay, how much history to
/// keep, and encryption (the audit's A5 and A7).
struct SettingsPane: View {
    @EnvironmentObject var model: SynkModel
    @State private var name = ""
    @State private var relay = ""
    @State private var keepVersions = 0
    @State private var maxAgeDays = 0
    @State private var gigabytes = 0.0

    var body: some View {
        Form {
            Section("This Mac") {
                TextField("Name", text: $name)
                Button("Save the Name") {
                    Task {
                        do {
                            _ = try await model.setName(name)
                            model.notice = "Saved the name."
                            await model.refresh()
                        } catch {
                            model.error = "Saving the name failed: \(error.localizedDescription)"
                        }
                    }
                }
                .disabled(name.trimmingCharacters(in: .whitespaces).isEmpty)
                Toggle("Open zSynk at login", isOn: Binding(
                    get: { model.loginEnabled },
                    set: { model.toggleLogin($0) }
                ))
            }
            Section {
                TextField("Relay", text: $relay, prompt: Text("wss://relay.example.com"))
                Button("Save the Relay") {
                    Task { await model.setRelay(relay) }
                }
            } header: {
                Text("Relay")
            } footer: {
                Text("Used when a paired device isn't on this network. Leave it empty for none.")
            }
            historySection
            EncryptionSection()
            MessageLines()
        }
        .formStyle(.grouped)
        .navigationTitle("Settings")
        .onAppear(perform: load)
    }

    private var historySection: some View {
        Section {
            Stepper(keepVersions == 0 ? "Every version of each file" : "\(keepVersions) versions of each file",
                    value: $keepVersions, in: 0...10_000)
            Stepper(maxAgeDays == 0 ? "However old" : "For \(maxAgeDays) days",
                    value: $maxAgeDays, in: 0...36_500)
            LabeledContent("Up to") {
                HStack {
                    TextField("GB", value: $gigabytes, format: .number)
                        .multilineTextAlignment(.trailing)
                        .frame(maxWidth: 100)
                    Text("GB")
                }
            }
            Button("Save the History Limits") {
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

/// Turns encryption of the versions and copies zSynk keeps on or off.
/// The passphrase is kept in the login keychain, so the app can start
/// syncing without asking (decision 0029).
struct EncryptionSection: View {
    @EnvironmentObject var model: SynkModel
    @State private var passphrase = ""
    @State private var again = ""
    @State private var working = false

    private var encrypted: Bool {
        model.status?.vaultEncrypted ?? false
    }

    var body: some View {
        Section {
            if encrypted {
                Text("The versions and copies zSynk keeps on this Mac are encrypted.")
                SecureField("Passphrase", text: $passphrase)
                Button("Turn Encryption Off") {
                    run { await model.disableEncryption(passphrase) }
                }
                .disabled(working || passphrase.trimmingCharacters(in: .whitespaces).isEmpty)
            } else {
                Text("The versions and copies zSynk keeps on this Mac are not encrypted.")
                SecureField("Passphrase", text: $passphrase)
                SecureField("The passphrase again", text: $again)
                if !again.isEmpty && trimmed(again) != trimmed(passphrase) {
                    Text("The passphrases don't match.").foregroundStyle(.red)
                }
                Button("Turn Encryption On") {
                    run { await model.enableEncryption(passphrase) }
                }
                .disabled(working || trimmed(passphrase).isEmpty || trimmed(again) != trimmed(passphrase))
            }
            if working {
                ProgressView("Rewriting every copy zSynk keeps. This can take a while.")
            }
        } header: {
            Text("Encryption")
        } footer: {
            Text("Your library folders stay as they are; this protects the history zSynk keeps. "
                 + "The passphrase is kept in your keychain. If you lose it and the keychain, "
                 + "this Mac's history can't be read, but your other devices still have their copies.")
        }
    }

    private func trimmed(_ text: String) -> String {
        text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func run(_ action: @escaping () async -> Bool) {
        working = true
        Task {
            if await action() {
                passphrase = ""
                again = ""
            }
            working = false
        }
    }
}

/// Shown while the daemon waits for the encryption passphrase: the
/// keychain has none for this data folder, or the one it has doesn't fit.
struct UnlockView: View {
    @EnvironmentObject var model: SynkModel
    let state: UnlockState
    @State private var passphrase = ""
    @State private var working = false

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("Enter your encryption passphrase")
                .font(.largeTitle.weight(.semibold))
            Text("zSynk encrypts the history it keeps on this Mac. Enter the passphrase you chose "
                 + "to start syncing. zSynk keeps it in your keychain, so you won't be asked again.")
                .foregroundStyle(.secondary)
            SecureField("Passphrase", text: $passphrase)
                .frame(maxWidth: 360)
                .onSubmit(unlock)
            HStack {
                Button("Start Syncing", action: unlock)
                    .buttonStyle(.borderedProminent)
                    .disabled(working || passphrase.trimmingCharacters(in: .whitespaces).isEmpty)
                if state.hasSaved {
                    Button("Forget the Saved Passphrase") {
                        Task { await model.forgetSavedPassphrase() }
                    }
                }
            }
            if working {
                ProgressView()
            }
            if let message = state.message {
                Text(message).foregroundStyle(.red)
            }
            Spacer()
        }
        .padding(28)
    }

    private func unlock() {
        working = true
        Task {
            await model.unlock(with: passphrase)
            working = false
        }
    }
}
