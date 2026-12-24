import AppKit
import SwiftUI

/// Pairs this Mac with another device, from either side: it shows a QR
/// code to scan or a link to copy, or takes the link another device shows.
struct PairPanel: View {
    @EnvironmentObject var model: SynkModel
    @State private var link = ""
    @State private var joining = false

    var body: some View {
        VStack(spacing: 12) {
            if let pair = model.pair {
                QRCodeView(text: pair.qr)
                    .id(pair.qr)
                    .frame(width: 200, height: 200)
                Text(pair.code)
                    .font(.system(size: 32, weight: .bold, design: .monospaced))
                    .textSelection(.enabled)
                Button("Copy pairing link") { copy(pair.qr) }
                Text("The code and the link pair one device and work for an hour. Send the link only to yourself.")
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
            Button(model.pair == nil ? "Show a pairing code" : "Make a new code") {
                Task { await model.offerPair() }
            }
            .buttonStyle(.borderedProminent)

            Text("Or paste the link that the other device shows.")
                .foregroundStyle(.secondary)
                .padding(.top, 8)
            HStack {
                TextField("synk://pair?…", text: $link)
                    .textFieldStyle(.roundedBorder)
                    .onSubmit { join() }
                Button("Pair") { join() }
                    .disabled(trimmed.isEmpty || joining)
            }
            .frame(maxWidth: 400)
            if joining {
                ProgressView()
                    .controlSize(.small)
            }
        }
    }

    private var trimmed: String {
        link.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    /// Joins the device whose link is in the field. The link stays there
    /// if it fails, so the user can try again.
    private func join() {
        guard !trimmed.isEmpty, !joining else { return }
        joining = true
        Task {
            if await model.join(link: trimmed) {
                link = ""
            }
            joining = false
        }
    }

    private func copy(_ text: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(text, forType: .string)
    }
}
