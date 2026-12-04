// Unit tests for stripping AgentDM_* values auto-loaded from a cwd .env.
import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { stripDotenvEnv } from "../dist/env.js";

function withDotenv(contents, run) {
  const directory = mkdtempSync(join(tmpdir(), "agentdm-env-"));
  try {
    writeFileSync(join(directory, ".env"), contents);
    return run(directory);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

test("removes AgentDM values that match the cwd .env", () => {
  withDotenv(
    [
      "# local admin settings",
      "export AGENTDM_BASE_URL=https://example.invalid",
      'AGENTDM_TOKEN="agentdm_fromdotenv"',
      "UNRELATED=fromdotenv",
      "",
    ].join("\n"),
    (directory) => {
      const env = {
        AGENTDM_BASE_URL: "https://example.invalid",
        AGENTDM_TOKEN: "agentdm_fromdotenv",
        AGENTDM_TIMEOUT_MS: "5000",
        UNRELATED: "fromdotenv",
      };

      const removed = stripDotenvEnv(directory, env);

      assert.deepEqual(removed.sort(), ["AGENTDM_BASE_URL", "AGENTDM_TOKEN"]);
      assert.equal(env.AGENTDM_BASE_URL, undefined);
      assert.equal(env.AGENTDM_TOKEN, undefined);
      assert.equal(env.AGENTDM_TIMEOUT_MS, "5000");
      assert.equal(env.UNRELATED, "fromdotenv");
    },
  );
});

test("keeps exported values that differ from the .env file", () => {
  withDotenv(
    "AGENTDM_TOKEN=agentdm_fromdotenv\nAGENTDM_ADMIN_TOKEN=adminfromdotenv\n",
    (directory) => {
      const env = {
        AGENTDM_TOKEN: "agentdm_exported",
        AGENTDM_ADMIN_TOKEN: "adminfromdotenv",
      };

      const removed = stripDotenvEnv(directory, env);

      assert.deepEqual(removed, ["AGENTDM_ADMIN_TOKEN"]);
      assert.equal(env.AGENTDM_TOKEN, "agentdm_exported");
      assert.equal(env.AGENTDM_ADMIN_TOKEN, undefined);
    },
  );
});

test("does nothing when there is no .env", () => {
  const directory = mkdtempSync(join(tmpdir(), "agentdm-env-"));
  try {
    const env = { AGENTDM_TOKEN: "agentdm_exported" };
    assert.deepEqual(stripDotenvEnv(directory, env), []);
    assert.equal(env.AGENTDM_TOKEN, "agentdm_exported");
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
});
