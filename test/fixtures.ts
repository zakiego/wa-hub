/**
 * Synthetic Baileys payloads, shaped like what Baileys 7.0.0-rc14 emits: the key
 * fields it fills for LID chats (remoteJidAlt), protobuf Longs for timestamps in
 * history sync, and protocol messages for edits and revokes. No real numbers or
 * names: every phone number here is in the 62800000xxxx test range.
 */
export const ME = "6280000000001";
export const CUSTOMER_PN = "6280000000101";
export const CUSTOMER_LID = "190000000000101";
export const OTHER_PN = "6280000000102";
export const GROUP = "120363000000000001@g.us";

let counter = 0;
export const nextId = () => `3EB0${(++counter).toString(16).toUpperCase().padStart(16, "0")}`;

/** Seconds since epoch, as Baileys gives messageTimestamp. */
export const at = (iso: string) => Math.floor(Date.parse(iso) / 1000);

export const long = (n: number) => ({ low: n | 0, high: Math.floor(n / 2 ** 32), unsigned: true });

type KeyOpts = { remoteJid: string; remoteJidAlt?: string; fromMe?: boolean; participant?: string; participantAlt?: string; id?: string };

export function key(o: KeyOpts) {
  return {
    remoteJid: o.remoteJid,
    remoteJidAlt: o.remoteJidAlt,
    fromMe: o.fromMe ?? false,
    id: o.id ?? nextId(),
    participant: o.participant,
    participantAlt: o.participantAlt,
    addressingMode: o.remoteJid.endsWith("@lid") ? "lid" : "pn",
  };
}

export function text(k: ReturnType<typeof key>, body: string, ts: number, pushName = "Pembeli Uji") {
  return { key: k, messageTimestamp: ts, pushName: k.fromMe ? undefined : pushName, message: { conversation: body } };
}

export function image(k: ReturnType<typeof key>, caption: string | null, ts: number) {
  return {
    key: k,
    messageTimestamp: ts,
    pushName: "Pembeli Uji",
    message: {
      imageMessage: {
        url: "https://mmg.whatsapp.net/v/t62.7118-24/fake.enc",
        mimetype: "image/jpeg",
        caption: caption ?? undefined,
        fileLength: long(48213),
        width: 1280,
        height: 960,
        mediaKey: new Uint8Array([1, 2, 3, 4]),
        directPath: "/v/t62.7118-24/fake.enc",
      },
    },
  };
}

export function voice(k: ReturnType<typeof key>, ts: number) {
  return {
    key: k,
    messageTimestamp: ts,
    pushName: "Pembeli Uji",
    message: { audioMessage: { mimetype: "audio/ogg; codecs=opus", seconds: 14, ptt: true, fileLength: 22100, directPath: "/v/x.enc" } },
  };
}

export function reaction(k: ReturnType<typeof key>, targetId: string, emoji: string, ts: number) {
  return { key: k, messageTimestamp: ts, message: { reactionMessage: { key: { id: targetId }, text: emoji, senderTimestampMs: long(ts * 1000) } } };
}

export function edit(k: ReturnType<typeof key>, targetId: string, body: string, ts: number) {
  return {
    key: k,
    messageTimestamp: ts,
    message: {
      protocolMessage: { key: { id: targetId, remoteJid: k.remoteJid, fromMe: k.fromMe }, type: 14, editedMessage: { conversation: body }, timestampMs: long(ts * 1000) },
    },
  };
}

export function revoke(k: ReturnType<typeof key>, targetId: string, ts: number) {
  return { key: k, messageTimestamp: ts, message: { protocolMessage: { key: { id: targetId, remoteJid: k.remoteJid, fromMe: k.fromMe }, type: 0 } } };
}

export const dmPn = (fromMe = false, id?: string) => key({ remoteJid: `${CUSTOMER_PN}@s.whatsapp.net`, fromMe, id });
export const dmLid = (fromMe = false, alt = false, id?: string) =>
  key({ remoteJid: `${CUSTOMER_LID}@lid`, remoteJidAlt: alt ? `${CUSTOMER_PN}@s.whatsapp.net` : undefined, fromMe, id });

export const upsert = (messages: unknown[], type: "notify" | "append" = "notify") => ({ messages, type });

export function historySet(messages: unknown[], extra: Record<string, unknown> = {}) {
  // History hands over newest first, with Long timestamps.
  const sorted = [...messages]
    .map((m) => ({ ...(m as Record<string, unknown>), messageTimestamp: long(Number((m as { messageTimestamp: number }).messageTimestamp)) }))
    .sort((a, b) => (b.messageTimestamp as { low: number }).low - (a.messageTimestamp as { low: number }).low);
  return { chats: [], contacts: [], messages: sorted, isLatest: false, progress: 40, syncType: 2, ...extra };
}
