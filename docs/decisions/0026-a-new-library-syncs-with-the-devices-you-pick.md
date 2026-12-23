# 0026: A new library syncs with the devices you pick

Date: 2026-12-17

## Context

Decision 0020 made sharing with every paired device a setting of its own, but a library added without saying whom to share it with still took that setting, and the Mac app and the phone never said. ROADMAP Phase 1 promises that library sharing is explicit (the 2026-12-17 audit's S3). The maintainer chose the strictest answer: a library syncs nowhere until the user ticks devices, including devices paired later.

## Decision

- A new library added without a device list, or without `shareAll`, syncs with no device. Its devices are what the user picks. An update that says neither keeps the library's devices, as before.
- The engine's `ShareLibrary` sets a library's devices and nothing else, and the local API serves it as `POST /v1/libraries/{id}/devices` with `{"shareWith": [...]}`, or `{"shareAll": true}` for every device. A body with neither picks none.
- The phone's bridge has `SetLibraryDevices(id, devices)`, a JSON array of device IDs. The phone offers no "every device" choice.
- The Mac app shows, for each library, the devices it syncs with and a menu to pick them, and for each paired device, the libraries it syncs and a menu to pick those; onboarding shows the same for each device paired there. The phone's library page has a toggle for each paired device.
- `synk enable` says when a library syncs with no device yet, and how to pick some. `--share-with all` stays, as an explicit choice of every device, now and later.
- Libraries that already have `shareAll`, which version 1 configs migrated to (decision 0020), keep it.

## Consequences

- Nothing syncs with a device the user didn't pick for it, so pairing a device for one library never opens another to it.
- Adding a library and pairing a device now take one more step: picking, on both devices, since each enforces its own list.
- Tests that sync must pick devices, as a user would: the engine's test helpers share with every paired device when a test names none, and the API, bridge, and Swift tests pick each other.
