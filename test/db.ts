/**
 * A fresh database per test: a file in its own temp folder, never `:memory:`,
 * because the client's transaction() opens a second connection and an in-memory
 * database exists only on the first. Folders go when the test process exits.
 */
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { openDb, type Db } from "../src/shared/db.ts";

const dirs: string[] = [];
process.on("exit", () => {
  for (const d of dirs) rmSync(d, { recursive: true, force: true });
});

export function tempDir(): string {
  const dir = mkdtempSync(join(tmpdir(), "wa-hub-test-"));
  dirs.push(dir);
  return dir;
}

/** One account's database, `vorneo` unless a test needs another. */
export function freshDb(account = "vorneo"): Promise<Db> {
  return openDb(join(tempDir(), "inbox.db"), { id: account, label: account });
}
