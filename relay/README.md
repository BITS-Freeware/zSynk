# Relay

When two paired devices can't reach each other directly (NAT, different networks), the daemon falls back to a relay. It dials the relay only after every direct address has failed, and it never records the relay as a peer's address. Set the relay with `synk relay wss://HOST`; `synk relay` shows it and `synk relay clear` removes it. The README's "Using the relay" section has the how-to.

There are two implementations of the same protocol, and either one works:

- **`synk-relay`**, the Go server in this package. `make build` builds `bin/synk-relay`; run it with `-addr :7430 -cert CERT.pem -key KEY.pem` (both, or neither for plain `ws://` behind a TLS proxy; one without the other is refused). It holds at most 1,024 rooms (`-max-rooms`), closes a room after 5 minutes with no traffic either way (`-idle`), and gives a request 10 seconds to send its headers. This is the one to run yourself, so that no user depends on a service of ours.
- **The Cloudflare Worker** in `relay/worker`, the optional hosted convenience.

## How it works

1. Both devices derive the same room name, 64 lowercase hex characters, from their public keys and the library being synced ([decisions 0012](../docs/decisions/0012-relay-secret-derives-from-peer-keys.md) and [0013](../docs/decisions/0013-relay-room-includes-the-library.md)). Each library of a pair gets its own room.
2. Each device opens `wss://<relay>/v1/rooms/<room>`. A room accepts at most two connections and forwards binary messages between them. When either side leaves, both are closed.
3. The devices run the same mutually authenticated TLS 1.3 session they use on the LAN, end to end inside the WebSocket stream. A `wss://` relay terminates only each WebSocket's outer TLS, so it sees the inner session's ciphertext, timing, and message sizes, never its content.

A room name is a rendezvous label, not an authentication factor. Someone who learns it can take a slot and block the room, but can't complete the pinned TLS handshake. Request URLs, and so room names, appear in the operator's logs. [docs/PROTOCOL.md](../docs/PROTOCOL.md) has the wire format and [docs/THREAT_MODEL.md](../docs/THREAT_MODEL.md) the relay operator's view.

Limits: binary messages only, each at most 1 MiB + 64 KiB. Text frames close the room with code 1003, and oversized messages close it with 1009.

## Develop and deploy the Worker

```bash
cd relay/worker
npm ci
npm run check     # wrangler types, tsc, and a dry-run bundle
npx wrangler deploy
```

Logs and traces are enabled in `wrangler.json`. The Worker logs one JSON line per event (`join`, `leave`, `rejected`, `error`) and never logs message contents.

## Alternatives

NAT traversal may not need a custom relay at all. QUIC hole punching with a relay fallback (for example, iroh) or Syncthing's public relays solve the same problem without running a service.
