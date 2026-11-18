/**
 * Cloudflare Access for the dashboard (ADR 0004). Access sits in front of `/app`
 * and adds a signed JWT to every request it lets through, in the
 * `Cf-Access-Jwt-Assertion` header. The app checks it itself rather than trusting
 * the tunnel: signature against the team's public keys, audience, issuer and expiry.
 * A valid identity reads and triages every account.
 *
 * Config: ACCESS_TEAM_DOMAIN (`<team>.cloudflareaccess.com`), ACCESS_AUD (the
 * application's audience tag) and, optionally, ACCESS_EMAILS (a comma list the
 * email must be in, a second lock behind the Access policy).
 */
import { createPublicKey, verify, type JsonWebKey, type KeyObject } from "node:crypto";

export type AccessConfig = {
  teamDomain: string;
  aud: string;
  emails?: readonly string[];
  fetchImpl?: typeof fetch;
  now?: () => number;
};

export type AccessIdentity = { email: string };

export type AccessVerifier = { verify(jwt: string): Promise<AccessIdentity | null> };

const CERTS_TTL_MS = 60 * 60_000;

const b64url = (s: string) => Buffer.from(s, "base64url");

export function accessFromEnv(env: NodeJS.ProcessEnv): AccessVerifier | null {
  if (!env.ACCESS_TEAM_DOMAIN || !env.ACCESS_AUD) return null;
  const emails = (env.ACCESS_EMAILS ?? "")
    .split(",")
    .map((e) => e.trim().toLowerCase())
    .filter(Boolean);
  return createAccessVerifier({ teamDomain: env.ACCESS_TEAM_DOMAIN, aud: env.ACCESS_AUD, emails });
}

export function createAccessVerifier(cfg: AccessConfig): AccessVerifier {
  const fetchImpl = cfg.fetchImpl ?? fetch;
  const now = cfg.now ?? (() => Date.now());
  const issuer = `https://${cfg.teamDomain.replace(/^https?:\/\//, "").replace(/\/+$/, "")}`;
  let keys = new Map<string, KeyObject>();
  let fetchedAt = 0;

  async function keyFor(kid: string): Promise<KeyObject | undefined> {
    // Refresh on a schedule, and once early when a kid is unknown (Access rotates keys).
    if (now() - fetchedAt > CERTS_TTL_MS || (!keys.has(kid) && now() - fetchedAt > 60_000)) {
      const res = await fetchImpl(`${issuer}/cdn-cgi/access/certs`);
      if (res.ok) {
        const body = (await res.json()) as { keys?: Array<JsonWebKey & { kid?: string }> };
        const next = new Map<string, KeyObject>();
        for (const k of body.keys ?? []) if (k.kid) next.set(k.kid, createPublicKey({ key: k, format: "jwk" }));
        keys = next;
        fetchedAt = now();
      }
    }
    return keys.get(kid);
  }

  return {
    async verify(jwt) {
      const parts = jwt.split(".");
      if (parts.length !== 3) return null;
      const [h, p, sig] = parts as [string, string, string];
      let header: { alg?: string; kid?: string };
      let claims: { aud?: string | string[]; iss?: string; exp?: number; nbf?: number; email?: string };
      try {
        header = JSON.parse(b64url(h).toString("utf8"));
        claims = JSON.parse(b64url(p).toString("utf8"));
      } catch {
        return null;
      }
      if (header.alg !== "RS256" || !header.kid) return null;
      const key = await keyFor(header.kid);
      if (!key) return null;
      if (!verify("RSA-SHA256", Buffer.from(`${h}.${p}`), key, b64url(sig))) return null;
      const aud = Array.isArray(claims.aud) ? claims.aud : [claims.aud];
      if (!aud.includes(cfg.aud)) return null;
      if (claims.iss !== issuer) return null;
      const t = now() / 1000;
      if (typeof claims.exp !== "number" || claims.exp < t) return null;
      if (typeof claims.nbf === "number" && claims.nbf > t + 60) return null;
      const email = String(claims.email ?? "").toLowerCase();
      if (!email) return null;
      if (cfg.emails?.length && !cfg.emails.includes(email)) return null;
      return { email };
    },
  };
}
