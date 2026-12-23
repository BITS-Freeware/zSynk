/**
 * Synk relay: splices the two WebSockets that join the same room.
 *
 * Peers are meant to run their mutually authenticated TLS 1.3 session end to
 * end through the splice, so the relay only ever forwards ciphertext. Room
 * names are 256-bit values derived from a secret both devices share. A room
 * name is a rendezvous secret, not an authentication factor: whoever learns it
 * can occupy a slot, but cannot complete the pinned TLS handshake.
 *
 * Uses the Durable Object WebSocket hibernation API so an idle pair costs
 * nothing while it stays connected.
 */
import { DurableObject } from "cloudflare:workers";

const ROOM_PATH = /^\/v1\/rooms\/([0-9a-f]{64})$/;

// Synk's own frames are at most 1 MiB plus framing and TLS record overhead.
const MAX_MESSAGE_BYTES = (1 << 20) + 64 * 1024;

// What a device sends before the other one joins waits in storage, which
// outlives hibernation, until the other device joins or the room ends. The
// dialing device sends its TLS hello as soon as it has joined and nothing
// more until it's answered, so the cap leaves plenty of room.
const MAX_PENDING_BYTES = 2 * MAX_MESSAGE_BYTES;
const PENDING = "pending:";
const PENDING_BYTES = "pendingBytes";
const PENDING_SEQ = "pendingSeq";

// How long a room holds a lone first device, as synk-relay does.
const ROOM_WAIT_MS = 30_000;

// What closeAll attaches to a socket: its session is over. The socket itself
// stays with the object until its device has answered the close frame, which
// may be after the next session has started in the room.
const OVER = "over";

export default {
  async fetch(request, env): Promise<Response> {
    const url = new URL(request.url);
    if (url.pathname === "/health") {
      return Response.json({ ok: true, name: "synk-relay" });
    }
    const match = ROOM_PATH.exec(url.pathname);
    if (!match) {
      return new Response("not found", { status: 404 });
    }
    if (request.method !== "GET" || request.headers.get("Upgrade") !== "websocket") {
      return new Response("expected websocket upgrade", { status: 426 });
    }
    return env.ROOM.getByName(match[1]).fetch(request);
  },
} satisfies ExportedHandler<Env>;

export class Room extends DurableObject<Env> {
  // The sockets of the session now in the room, without those of an earlier
  // one that are still closing.
  private present(): WebSocket[] {
    return this.ctx.getWebSockets().filter((ws) => ws.deserializeAttachment() !== OVER);
  }

  async fetch(_request: Request): Promise<Response> {
    const here = this.present().length;
    if (here >= 2) {
      return new Response("room full", { status: 409 });
    }
    const [client, server] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(server);
    if (here === 0) {
      // A new room: nothing from an earlier one is handed on, and the
      // device waits for the other one only so long.
      this.clearPending();
      await this.ctx.storage.setAlarm(Date.now() + ROOM_WAIT_MS);
    } else {
      // Hand the new device what the other one sent while it was alone,
      // in order, before anything it sends from now on.
      const kv = this.ctx.storage.kv;
      for (const [, frame] of kv.list<ArrayBuffer>({ prefix: PENDING })) {
        server.send(frame);
      }
      this.clearPending();
      await this.ctx.storage.deleteAlarm();
    }
    log("join", { sockets: here + 1 });
    return new Response(null, { status: 101, webSocket: client });
  }

  // The wait for the second device ran out.
  async alarm() {
    if (this.present().length < 2) {
      this.closeAll(1001, "no peer joined");
    }
  }

  async webSocketMessage(ws: WebSocket, message: string | ArrayBuffer) {
    if (ws.deserializeAttachment() === OVER) {
      return;
    }
    if (typeof message === "string") {
      log("rejected", { reason: "text frame" });
      this.closeAll(1003, "binary frames only");
      return;
    }
    if (message.byteLength > MAX_MESSAGE_BYTES) {
      log("rejected", { reason: "oversize", size: message.byteLength });
      this.closeAll(1009, "message too large");
      return;
    }
    const others = this.present().filter((peer) => peer !== ws);
    if (others.length === 0) {
      this.keepPending(message);
      return;
    }
    for (const peer of others) {
      try {
        peer.send(message);
      } catch {
        // The other side is already gone; its close event tears the room down.
      }
    }
  }

  // keepPending stores a frame for the device that hasn't joined yet.
  private keepPending(message: ArrayBuffer) {
    const kv = this.ctx.storage.kv;
    const bytes = (kv.get<number>(PENDING_BYTES) ?? 0) + message.byteLength;
    if (bytes > MAX_PENDING_BYTES) {
      log("rejected", { reason: "too much before the peer joined", size: bytes });
      this.closeAll(1009, "too much data before the other device joined");
      return;
    }
    const seq = (kv.get<number>(PENDING_SEQ) ?? 0) + 1;
    kv.put(PENDING + String(seq).padStart(12, "0"), message);
    kv.put(PENDING_SEQ, seq);
    kv.put(PENDING_BYTES, bytes);
  }

  private clearPending() {
    const kv = this.ctx.storage.kv;
    for (const [key] of kv.list({ prefix: PENDING })) {
      kv.delete(key);
    }
    kv.delete(PENDING_SEQ);
    kv.delete(PENDING_BYTES);
  }

  async webSocketClose(ws: WebSocket, code: number, reason: string) {
    if (ws.deserializeAttachment() === OVER) {
      return; // the end of a session that closeAll has already ended
    }
    this.closeAll(sendableCode(code), reason);
  }

  async webSocketError(ws: WebSocket, error: unknown) {
    if (ws.deserializeAttachment() === OVER) {
      return;
    }
    log("error", { error: String(error) });
    this.closeAll(1011, "peer error");
  }

  // A splice with one end missing is useless, so either side leaving closes
  // both, and nothing either sent is kept.
  private closeAll(code: number, reason: string) {
    for (const ws of this.present()) {
      ws.serializeAttachment(OVER);
      try {
        ws.close(code, reason);
      } catch {
        // Already closed.
      }
    }
    this.clearPending();
    void this.ctx.storage.deleteAlarm();
    log("leave", { code });
  }
}

// 1005 and 1006 are reported to handlers but may not be sent in a Close frame.
function sendableCode(code: number): number {
  if (code === 1000 || (code >= 1001 && code <= 1014 && code !== 1005 && code !== 1006) || (code >= 3000 && code <= 4999)) {
    return code;
  }
  return 1000;
}

function log(event: string, fields: Record<string, unknown>) {
  console.log(JSON.stringify({ event, ...fields }));
}
