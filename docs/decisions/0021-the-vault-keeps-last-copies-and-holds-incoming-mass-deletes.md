# 0021: The vault keeps last copies, and incoming mass deletes are held

Date: 2026-12-17

## Context

The vault is the last line of defence for every overwrite and delete. It
kept 20 versions of each path, for 30 days, in 10 GiB, and the limits
weren't settable. Over 10 GiB the hourly tidy removed the oldest copies,
a path's only copy included, so for a library over 10 GiB the promise
that a peer's delete leaves the bytes in the receiving device's vault was
false within the hour. Deletes that arrived from a peer weren't braked:
the mass-delete brake held only what a device's own scan found (the
2026-12-17 audit's E4).

How much history to keep is the user's choice: reasonable defaults, and
as much disk as the user wants to spend on it.

## Decision

- No limit removes a file's last copy. A path's newest version, which is
  the only copy of what was replaced or deleted since, stays until the
  user clears it (`synk vault clear --older-than DAYS`). The count and
  age limits never applied to it; now the size limit doesn't either.
- The limits are settings: `keepVersions`, `maxAgeDays`, and `maxBytes`
  under `vault` in the config, `synk vault set`, and
  `POST /v1/vault/settings`. Left out, they are 20 versions, 30 days, and
  10 GiB. In each, 0 is no limit. A negative limit is refused, in the API
  and when the config loads.
- When last copies and held copies alone take more than the size limit,
  the vault goes over it rather than remove them. The daemon logs it at
  each tidy, `synk doctor` reports it, and status carries the limits and
  what the vault holds.
- A device brakes the deletes a peer sends as it brakes the deletes its
  own scan finds: when more than 50 files, or more than a tenth of the
  library and at least 10, would lose their content at once, the deletes
  are held. A delete whose content stays in the library, as when a folder
  moves, doesn't count. Held deletes show with the scan's in status, and
  `synk confirm-deletes` and `synk restore-deletes` handle both kinds.
- Confirming applies the held deletes. A file that changed on this device
  since its delete was held stays, since the delete no longer covers it.
  The copies the deletes leave in the vault are held: no limit removes
  them, not even the count a later snapshot of the path enforces, until
  the user releases them (`synk vault release`). Released, each is still
  its file's last copy.
- Restoring keeps the files and gives each a version newer than the
  delete, so the next sync sends them back to the device that deleted
  them.
- Held deletes from a peer are kept in memory, by library and device. A
  restart forgets them and the next sync holds them again. Unpairing the
  device drops them, and the files stay.

## Consequences

- A user confirms a mass delete on each device it reaches. On one Mac and
  one iPhone that is twice; it is the price of a delete that can't remove
  a library's content from every device at once.
- The vault can grow past its size limit with deleted files' last copies.
  Clearing them is the user's call, and the warning says how.
- A hostile paired device can still delete a library's files below the
  brake, a few at a time, or overwrite a file until its older versions
  fall past the count and age limits. Every deleted or replaced file's
  last copy stays in the vault all the same. Raising the limits, or
  setting them to 0, keeps more.
- The iPhone app shows no held deletes yet, so a mass delete that reaches
  the phone stays held there, with the files in place, until the app can
  confirm it or the library is removed.
