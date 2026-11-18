/**
 * Mints, lists and revokes wa-hub tokens (ADR 0004) in the token file the app reads.
 * The app re-reads the file on change, so nothing needs a restart.
 *
 *   node scripts/token.ts mint --name vorneo-worker --accounts vorneo [--triage] [--file F]
 *   node scripts/token.ts list [--file F]
 *   node scripts/token.ts revoke <id> [--file F]
 *
 * F defaults to WA_HUB_TOKENS, else ~/.secrets/wa-hub/tokens.json. `mint` prints the
 * token once, on stdout and nothing else, so it can go straight into a secret:
 *
 *   node scripts/token.ts mint --name vorneo-worker --accounts vorneo | npx wrangler@4 pages secret put WA_API_TOKEN ...
 */
import { existsSync, mkdirSync, readFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import { ACCOUNT_ID_RE } from "../src/shared/accounts.ts";
import { mintToken, parseTokens, writeTokens, type Scope } from "../src/api/tokens.ts";

const args = process.argv.slice(2);
const flag = (name: string) => {
  const i = args.indexOf(`--${name}`);
  return i >= 0 ? args[i + 1] : undefined;
};
const file = flag("file") ?? process.env.WA_HUB_TOKENS ?? join(homedir(), ".secrets/wa-hub/tokens.json");
const records = existsSync(file) ? parseTokens(readFileSync(file, "utf8")) : [];
const fail = (msg: string): never => {
  console.error(msg);
  process.exit(1);
};

switch (args[0]) {
  case "mint": {
    const name = flag("name") ?? fail("--name is required");
    const accounts = (flag("accounts") ?? fail("--accounts is required: a comma list, or * for every account")).split(",").map((a) => a.trim());
    for (const a of accounts) if (a !== "*" && !ACCOUNT_ID_RE.test(a)) fail(`bad account id ${a}`);
    if (records.some((r) => r.name === name)) fail(`a token named ${name} exists; revoke it first`);
    const scopes: Scope[] = args.includes("--triage") ? ["read", "triage"] : ["read"];
    const { token, record } = mintToken({ name, accounts, scopes });
    mkdirSync(dirname(file), { recursive: true, mode: 0o700 });
    writeTokens(file, [...records, record]);
    console.error(`minted ${record.id} (${name}): accounts ${accounts.join(", ")}; scopes ${scopes.join(", ")}; in ${file}`);
    console.log(token);
    break;
  }
  case "list":
    for (const r of records) {
      console.log(`${r.id}  ${r.name.padEnd(24)} ${r.accounts.join(",").padEnd(20)} ${r.scopes.join(",").padEnd(12)} ${new Date(r.createdAt).toISOString()}`);
    }
    if (records.length === 0) console.error(`no tokens in ${file}`);
    break;
  case "revoke": {
    const id = args[1] ?? fail("usage: revoke <id>");
    const left = records.filter((r) => r.id !== id);
    if (left.length === records.length) fail(`no token ${id} in ${file}`);
    writeTokens(file, left);
    console.error(`revoked ${id}`);
    break;
  }
  default:
    fail("usage: node scripts/token.ts mint --name N --accounts a,b [--triage] | list | revoke <id>  [--file F]");
}
