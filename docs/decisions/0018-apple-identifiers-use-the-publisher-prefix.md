# 0018 — Apple identifiers use the publisher's prefix

## Context

The Apple identifiers were chosen before the project had a publisher: the app was `com.zyniker.synk`, the File Provider extension `com.zyniker.synk.fileprovider`, the app group `group.com.zyniker.synk`, and the background tasks `com.zyniker.synk.refresh` and `com.zyniker.synk.processing`. The project is now published as zSynk under the `com.bristleconeit` prefix. No build has been uploaded to App Store Connect or distributed with these identifiers, so they can still change; once a build ships, the bundle ID and app group cannot change without breaking installs.

## Decision

Every Apple identifier moves to `com.bristleconeit.zsynk`:

- App: `com.bristleconeit.zsynk`
- File Provider extension: `com.bristleconeit.zsynk.fileprovider`
- App group: `group.com.bristleconeit.zsynk`
- Background tasks: `com.bristleconeit.zsynk.refresh` and `com.bristleconeit.zsynk.processing`
- `bundleIdPrefix` in `project.yml`: `com.bristleconeit`

This supersedes the identifiers named in decisions 0011 and 0014; their reasoning stands.

## Consequences

- Nothing on disk migrates: no installed build used the old identifiers outside development. A development install with the old bundle ID is a different app to the system and can be deleted.
- The background-sync test that matches registered identifiers against the Info.plist keeps the two in step.
- The App IDs and the app group must be registered under the new identifiers before a signed build.
