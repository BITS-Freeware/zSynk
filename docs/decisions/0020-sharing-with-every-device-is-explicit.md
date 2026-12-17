# 0020: Sharing with every device is a value of its own

Date: 2026-12-17

## Context

A library's share list named the devices it syncs with, and an empty
list meant every paired device. Unpairing a device takes it off every
list, so a library shared with one device became shared with all the
others the moment that device was unpaired, including devices paired
for other libraries (the 2026-12-17 audit's S1). Nothing told the user.

## Decision

- The config gains `shareAll`. A library with it syncs with every paired
  device, including devices paired later. Otherwise it syncs with the
  devices on its `shareWith` list alone, and with no device when the
  list is empty.
- The config format becomes version 2. Loading a version 1 config gives
  every library with an empty list `shareAll`, so each library keeps the
  devices it synced with. A config from a later version is refused
  rather than read, because a field this version doesn't know could be
  one that narrows sharing.
- Unpairing a library's last listed device leaves it shared with no
  device, and the event stream and log say so.
- The local API takes `shareAll: true` for every device, a list for
  named devices, and an empty list for none. An update with neither
  keeps the library's sharing. A new library with neither syncs with
  every device, as before; whether adding a library should ask is the
  audit's S3, decided separately. (Decision 0026 settled it: a new
  library with neither syncs with no device until the user picks some.)
- `synk enable --share-with` takes device IDs, `all`, or `none`.

## Consequences

- No unpair, and no edit of a list, can widen who a library syncs with.
- A library left with no device stays on disk and keeps scanning, but
  doesn't sync until the user shares it again.
- A Synk from before this decision reading a version 2 config would read
  an empty list as every device again. No release exists from before it,
  so this affects development builds only.
