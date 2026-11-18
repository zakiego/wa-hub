/**
 * Baileys messages in, plain rows out. Pure: no database, no socket, no Baileys at
 * runtime, so the fixtures in test/ drive it directly.
 *
 * The shapes are typed loosely on purpose. History sync hands over protobuf objects
 * (Long timestamps, Uint8Array keys), live events hand over plain ones, and a replay
 * reads JSON back from raw_events. Everything here reads fields defensively.
 */
import { digitsOf, identityOf, jidKind, personJid } from "../shared/jid.ts";

type Any = any;

export type MessageType =
  | "text"
  | "image"
  | "video"
  | "audio"
  | "document"
  | "sticker"
  | "location"
  | "contacts"
  | "poll"
  | "reaction"
  | "interactive"
  | "system"
  | "unsupported";

export type ChatRef =
  | { kind: "dm"; pn: string | null; lid: string | null }
  | { kind: "group"; jid: string };

export type MediaInfo = {
  kind: "image" | "video" | "audio" | "document" | "sticker";
  mime: string | null;
  bytes: number | null;
  filename: string | null;
  seconds: number | null;
  width: number | null;
  height: number | null;
  voiceNote: boolean;
};

export type NormalizedMessage = {
  waMessageId: string;
  chat: ChatRef;
  fromMe: boolean;
  senderJid: string | null;
  senderName: string | null;
  /** Phone and LID digits of the sender when the key carried both: a mapping. */
  senderIdentity: { pn: string | null; lid: string | null };
  type: MessageType;
  body: string | null;
  quotedWaMessageId: string | null;
  reactionEmoji: string | null;
  reactionTo: string | null;
  sentAt: number;
  revoked: boolean;
  media: MediaInfo | null;
};

export type Normalized =
  | { kind: "message"; message: NormalizedMessage }
  | { kind: "edit"; targetId: string; chat: ChatRef; body: string | null; at: number }
  | { kind: "revoke"; targetId: string; chat: ChatRef; at: number }
  | { kind: "skip"; reason: string };

/** Protobuf Long, number, string or bigint to a number. */
export function toNumber(v: Any): number | null {
  if (v == null) return null;
  if (typeof v === "number") return v;
  if (typeof v === "bigint") return Number(v);
  if (typeof v === "string") return Number(v) || null;
  if (typeof v === "object" && "low" in v) {
    const low = v.low >>> 0;
    const high = v.high | 0;
    return high * 2 ** 32 + low;
  }
  return null;
}

/** Strips the wrappers WhatsApp puts around content (ephemeral, view once, ...). */
export function unwrap(message: Any): Any {
  let m = message;
  for (let i = 0; i < 5 && m; i++) {
    const inner =
      m.ephemeralMessage?.message ??
      m.viewOnceMessage?.message ??
      m.viewOnceMessageV2?.message ??
      m.viewOnceMessageV2Extension?.message ??
      m.documentWithCaptionMessage?.message ??
      m.deviceSentMessage?.message ??
      m.editedMessage?.message;
    if (!inner) break;
    m = inner;
  }
  return m;
}

/** Which chat a key belongs to, or null for statuses, newsletters and broadcasts. */
export function chatOf(key: Any): ChatRef | null {
  const remote: string | undefined = key?.remoteJid;
  const kind = jidKind(remote);
  if (kind === "group") return { kind: "group", jid: remote! };
  if (kind === "pn" || kind === "lid") {
    const { pn, lid } = identityOf([remote, key?.remoteJidAlt, key?.senderPn, key?.senderLid]);
    return { kind: "dm", pn, lid };
  }
  return null;
}

const PROTOCOL_REVOKE = 0;
const PROTOCOL_EDIT = 14;
const STUB_REVOKE = 1;

function textOf(c: Any): string | null {
  const t =
    c.conversation ??
    c.extendedTextMessage?.text ??
    c.imageMessage?.caption ??
    c.videoMessage?.caption ??
    c.documentMessage?.caption ??
    null;
  return typeof t === "string" && t.length > 0 ? t : null;
}

function quotedOf(c: Any): string | null {
  for (const v of Object.values(c ?? {})) {
    const id = (v as Any)?.contextInfo?.stanzaId;
    if (typeof id === "string" && id) return id;
  }
  return null;
}

function mediaOf(c: Any): MediaInfo | null {
  const pick = (m: Any, kind: MediaInfo["kind"], extra: Partial<MediaInfo> = {}): MediaInfo => ({
    kind,
    mime: m.mimetype ?? null,
    bytes: toNumber(m.fileLength),
    filename: m.fileName ?? null,
    seconds: toNumber(m.seconds),
    width: toNumber(m.width),
    height: toNumber(m.height),
    voiceNote: false,
    ...extra,
  });
  if (c.imageMessage) return pick(c.imageMessage, "image");
  if (c.videoMessage) return pick(c.videoMessage, "video");
  if (c.ptvMessage) return pick(c.ptvMessage, "video");
  if (c.audioMessage) return pick(c.audioMessage, "audio", { voiceNote: !!c.audioMessage.ptt });
  if (c.documentMessage) return pick(c.documentMessage, "document");
  if (c.stickerMessage) return pick(c.stickerMessage, "sticker");
  return null;
}

/** The type and body of a content message that isn't media or a protocol message. */
function describe(c: Any): { type: MessageType; body: string | null } {
  if (c.conversation != null || c.extendedTextMessage) return { type: "text", body: textOf(c) };
  const loc = c.locationMessage ?? c.liveLocationMessage;
  if (loc) {
    const lat = Number(loc.degreesLatitude);
    const lng = Number(loc.degreesLongitude);
    const label = [loc.name, loc.address].filter(Boolean).join(", ");
    return { type: "location", body: `${label ? `${label} ` : ""}(${lat}, ${lng})`.trim() };
  }
  if (c.contactMessage) return { type: "contacts", body: c.contactMessage.displayName ?? null };
  if (c.contactsArrayMessage) {
    const names = (c.contactsArrayMessage.contacts ?? []).map((x: Any) => x.displayName).filter(Boolean);
    return { type: "contacts", body: names.join(", ") || c.contactsArrayMessage.displayName || null };
  }
  const poll = c.pollCreationMessage ?? c.pollCreationMessageV2 ?? c.pollCreationMessageV3;
  if (poll) {
    const opts = (poll.options ?? []).map((o: Any) => o.optionName).filter(Boolean);
    return { type: "poll", body: [poll.name, ...opts.map((o: string) => `- ${o}`)].join("\n") };
  }
  const interactive =
    c.buttonsMessage?.contentText ??
    c.templateMessage?.hydratedTemplate?.hydratedContentText ??
    c.listMessage?.description ??
    c.interactiveMessage?.body?.text ??
    c.buttonsResponseMessage?.selectedDisplayText ??
    c.listResponseMessage?.title ??
    c.templateButtonReplyMessage?.selectedDisplayText;
  if (interactive != null) return { type: "interactive", body: String(interactive) };
  return { type: "unsupported", body: null };
}

/** Message timestamps are seconds; everything stored is milliseconds. */
function sentAtOf(msg: Any, fallback: number): number {
  const s = toNumber(msg.messageTimestamp);
  return s ? s * 1000 : fallback;
}

export function normalizeMessage(msg: Any, now: number): Normalized {
  const key = msg?.key;
  const id: string | undefined = key?.id;
  if (!id) return { kind: "skip", reason: "no key id" };
  const chat = chatOf(key);
  if (!chat) return { kind: "skip", reason: `not a chat: ${key.remoteJid}` };

  const fromMe = !!key.fromMe;
  const sentAt = sentAtOf(msg, now);
  const content = unwrap(msg.message);

  // Protocol messages patch another row instead of becoming one.
  const protocol = content?.protocolMessage;
  if (protocol) {
    const targetId: string | undefined = protocol.key?.id;
    const type = toNumber(protocol.type) ?? -1;
    if (targetId && type === PROTOCOL_REVOKE) return { kind: "revoke", targetId, chat, at: sentAt };
    if (targetId && type === PROTOCOL_EDIT) {
      const edited = unwrap(protocol.editedMessage);
      const at = toNumber(protocol.timestampMs) ?? sentAt;
      return { kind: "edit", targetId, chat, body: edited ? textOf(edited) : null, at };
    }
    return { kind: "skip", reason: `protocol ${type}` };
  }

  const group = chat.kind === "group";
  const senderJid = group ? personJid(key.participant) ?? personJid(key.participantAlt) : null;
  const senderIdentity = group
    ? identityOf([key.participant, key.participantAlt, key.participantPn, key.participantLid])
    : chat.kind === "dm"
      ? { pn: chat.pn, lid: chat.lid }
      : { pn: null, lid: null };

  const base = {
    waMessageId: id,
    chat,
    fromMe,
    senderJid,
    senderName: fromMe ? null : (msg.pushName ?? msg.verifiedBizName ?? null),
    senderIdentity,
    quotedWaMessageId: null as string | null,
    reactionEmoji: null as string | null,
    reactionTo: null as string | null,
    sentAt,
    revoked: false,
    media: null as MediaInfo | null,
  };

  // History hands over revoked messages as an empty stub with the original key.
  const stub = toNumber(msg.messageStubType);
  if (!content && stub === STUB_REVOKE) {
    return { kind: "message", message: { ...base, type: "text", body: null, revoked: true } };
  }
  if (!content) {
    if (stub) {
      const params = (msg.messageStubParameters ?? []).join(", ");
      return { kind: "message", message: { ...base, type: "system", body: `stub ${stub}${params ? `: ${params}` : ""}` } };
    }
    return { kind: "skip", reason: "no content" };
  }

  if (content.reactionMessage) {
    const r = content.reactionMessage;
    return {
      kind: "message",
      message: {
        ...base,
        type: "reaction",
        body: null,
        reactionEmoji: r.text ? String(r.text) : "",
        reactionTo: r.key?.id ?? null,
      },
    };
  }

  const media = mediaOf(content);
  if (media) {
    return {
      kind: "message",
      message: { ...base, type: media.kind, body: textOf(content), media, quotedWaMessageId: quotedOf(content) },
    };
  }

  const { type, body } = describe(content);
  if (type === "unsupported") {
    // Pure plumbing (key distribution, context info only) carries nothing to show.
    const keys = Object.keys(content).filter((k) => k !== "messageContextInfo" && k !== "senderKeyDistributionMessage");
    if (keys.length === 0) return { kind: "skip", reason: "plumbing only" };
  }
  return { kind: "message", message: { ...base, type, body, quotedWaMessageId: quotedOf(content) } };
}

/**
 * `messages.update` entries Baileys emits for edits and revokes. The same change
 * also arrives as a protocol message in `messages.upsert`; applying both is
 * harmless because the store's patches are idempotent.
 */
export function normalizeUpdate(u: Any, now: number): Normalized {
  const id: string | undefined = u?.key?.id;
  const chat = chatOf(u?.key);
  if (!id || !chat) return { kind: "skip", reason: "update without key" };
  const upd = u.update ?? {};
  if (upd.message === null && toNumber(upd.messageStubType) === STUB_REVOKE) {
    return { kind: "revoke", targetId: id, chat, at: now };
  }
  const edited = upd.message?.editedMessage?.message;
  if (edited) {
    const ts = toNumber(upd.messageTimestamp);
    return { kind: "edit", targetId: id, chat, body: textOf(unwrap(edited)), at: ts ? ts * 1000 : now };
  }
  return { kind: "skip", reason: "update without edit or revoke" };
}

/** LID <-> phone pairs from any shape Baileys uses for them. */
export function mappingOf(m: Any): { lid: string; pn: string } | null {
  const lid = digitsOf(m?.lid);
  const pn = digitsOf(m?.pn ?? m?.phoneNumber);
  if (!lid || !pn) return null;
  if (jidKind(m.lid) !== "lid" && !String(m.lid).match(/^\d+$/)) return null;
  return { lid, pn };
}
