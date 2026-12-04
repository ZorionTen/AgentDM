// Removes AgentDM_* values that were auto-loaded from a `.env` file in the
// current working directory.
//
// Bun-compiled binaries load `<cwd>/.env` into process.env on startup. Run from
// a checkout, that silently overrides a paired agent token with whatever admin
// token the repo happens to define. Values explicitly exported in the real
// shell environment must keep working, so only exact matches are removed.
import { readFileSync } from "node:fs";
import { join } from "node:path";

export type Env = Record<string, string | undefined>;

/** Keys that a project `.env` must never be allowed to override. */
const GUARDED_KEYS = new Set([
  "AGENTDM_BASE_URL",
  "AGENTDM_TOKEN",
  "AGENTDM_ADMIN_TOKEN",
  "AGENTDM_TIMEOUT_MS",
]);

/** Parses simple KEY=VALUE lines; comments and blank lines are ignored. */
function parseDotenv(contents: string): Map<string, string> {
  const values = new Map<string, string>();
  for (const rawLine of contents.split(/\r?\n/)) {
    let line = rawLine.trim();
    if (line === "" || line.startsWith("#")) {
      continue;
    }
    if (line.startsWith("export ")) {
      line = line.slice("export ".length).trim();
    }
    const equals = line.indexOf("=");
    if (equals <= 0) {
      continue;
    }
    const key = line.slice(0, equals).trim();
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key)) {
      continue;
    }
    values.set(key, unquote(line.slice(equals + 1).trim()));
  }
  return values;
}

function unquote(value: string): string {
  const quote = value[0];
  if (
    value.length >= 2 &&
    (quote === '"' || quote === "'") &&
    value.endsWith(quote)
  ) {
    return value.slice(1, -1);
  }
  return value;
}

/**
 * Deletes guarded variables whose current value came from `<cwd>/.env`.
 * Returns the removed key names; values are never printed or logged.
 */
export function stripDotenvEnv(
  cwd: string = process.cwd(),
  env: Env = process.env,
): string[] {
  let contents: string;
  try {
    contents = readFileSync(join(cwd, ".env"), "utf8");
  } catch {
    // No .env (or an unreadable one) means nothing was auto-loaded.
    return [];
  }

  const removed: string[] = [];
  for (const [key, value] of parseDotenv(contents)) {
    if (!GUARDED_KEYS.has(key) || env[key] !== value) {
      continue;
    }
    delete env[key];
    removed.push(key);
  }
  return removed;
}
