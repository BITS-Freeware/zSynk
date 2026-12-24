# 0032: Devices pair by link, and don't announce themselves

Date: 2026-12-23

## Context

The Mac app's onboarding had a "discover nearby" list over Bonjour. It never paired two devices. It read each device's address before the address had arrived, and its Pair button sent the other device an offer that this Mac had made, which only this Mac could accept. From the first search until the app quit, the Mac also announced its device ID to everyone on the network.

Repairing it takes more than those two bugs. A device found on a network proves nothing about whose it is, so the user would have to check, on both devices, that each is talking to the other. That is a new step in the protocol. Meanwhile the box for pasting a pairing link did nothing, so two Macs could pair only from the command line.

## Decision

- The list, the announcement, and the search for other devices are gone. zSynk doesn't announce itself on the network.
- Two devices pair by the offer that one of them shows, as a QR code or a link. The Mac app shows both, copies the link, and takes a pasted one. The protocol is the one that was there.
- A device refuses its own offer, which would pair it with itself.
- Discovery may come back as an optional feature, off by default, with digits to compare on both devices. The roadmap says what it must meet. The maintainer chose both: the list goes now, and a later one is opt-in, because zSynk shouldn't give out information without need.

## Consequences

- Pairing two Macs needs a way to move the link from one to the other, such as AirDrop or a shared clipboard. Whoever has the link can pair until it's used or an hour has passed.
- The `_synk._tcp.` Bonjour type that decision 0022 kept has no user any more.
