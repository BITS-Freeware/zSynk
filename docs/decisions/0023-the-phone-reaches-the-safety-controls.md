# 0023: The phone reaches the engine's safety controls

Date: 2026-12-17

## Context

The iPhone app embeds the engine through the `mobile` package (decision 0008), which exported only opening, status, libraries, pausing, removing, syncing, and pairing. Everything a user needs when something goes wrong was out of reach: a phone couldn't confirm or restore the deletes its libraries held, list or restore versions, unpair a device, or set a relay. Since decision 0021, a mass delete a paired device sends is held on the receiving device until its user decides, so on a phone such a hold could never end. Without a relay, the phone also couldn't take part in sync across networks (Phase 6).

## Decision

The `mobile` package exports the safety controls, each answering with the shape the REST API serves for the same call: held deletes, confirming them (with the list the user was shown, as the API requires) and restoring them; versions and restoring one; unpairing; the relay; the device name; ignore patterns; and the vault's limits, release, and clear.

The iPhone app uses them: a page for each library shows its held deletes, with a choice to keep the files or delete them, and its history, where any version can be put back and the copies mass deletes left can be released. Paired devices can be unpaired. A Settings screen has the device's name, the relay, and the history limits, where 0 is no limit, as on the Mac.

Encryption at rest stays a Mac setting. Turning it on needs a passphrase at every start, which the phone would have to keep in the keychain. iOS's data protection already encrypts the app's files with a key tied to the passcode, though by default they can be read once the phone has been unlocked after a restart, so it is weaker than a passphrase only the user knows.

## Consequences

- A mass delete that reaches the phone can be kept or confirmed there.
- The phone can use a relay, so it can sync with a Mac on another network.
- The bridge's Go tests cover each call; the Swift screens are built and run only in CI and on a device.
- Encrypting the phone's vault and blob store is left for later, with a keychain-held passphrase.
