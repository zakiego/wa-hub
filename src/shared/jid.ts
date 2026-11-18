/**
 * WhatsApp addresses. Baileys 7 delivers a person either as a phone JID
 * (`6281234567890@s.whatsapp.net`) or as a LID (`123456789012345@lid`), and a device
 * suffix (`:12`) may ride along on either.
 */
export type JidKind = "pn" | "lid" | "group" | "broadcast" | "newsletter" | "other";

export function jidKind(jid: string | null | undefined): JidKind {
  if (!jid) return "other";
  if (jid === "status@broadcast" || jid.endsWith("@broadcast")) return "broadcast";
  if (jid.endsWith("@s.whatsapp.net") || jid.endsWith("@c.us")) return "pn";
  if (jid.endsWith("@lid")) return "lid";
  if (jid.endsWith("@g.us")) return "group";
  if (jid.endsWith("@newsletter")) return "newsletter";
  return "other";
}

/** The user part without device suffix: `628123:4@s.whatsapp.net` -> `628123`. */
export function digitsOf(jid: string | null | undefined): string | null {
  if (!jid) return null;
  const user = jid.split("@")[0]!.split(":")[0]!;
  return /^\d+$/.test(user) ? user : null;
}

export const pnJid = (digits: string) => `${digits}@s.whatsapp.net`;
export const lidJid = (digits: string) => `${digits}@lid`;

/** The bare JID of a person (no device), or null for anything that isn't one. */
export function personJid(jid: string | null | undefined): string | null {
  const kind = jidKind(jid);
  const d = digitsOf(jid);
  if (!d) return null;
  if (kind === "pn") return pnJid(d);
  if (kind === "lid") return lidJid(d);
  return null;
}

/** Splits a set of addresses for one person into its phone and LID digits. */
export function identityOf(jids: Array<string | null | undefined>): { pn: string | null; lid: string | null } {
  let pn: string | null = null;
  let lid: string | null = null;
  for (const j of jids) {
    const kind = jidKind(j);
    if (kind === "pn" && !pn) pn = digitsOf(j);
    if (kind === "lid" && !lid) lid = digitsOf(j);
  }
  return { pn, lid };
}
