// Unit tests for credential paths, storage, and secret redaction.
import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, statSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  credentialsPath,
  deleteCredentials,
  loadCredentials,
  redactSecrets,
  saveCredentials,
} from "../dist/credentials.js";

test("uses XDG_CONFIG_HOME on POSIX", () => {
  const file = credentialsPath({
    platform: "linux",
    env: { XDG_CONFIG_HOME: "/tmp/xdg" },
    home: "/home/agent",
  });
  assert.equal(file, "/tmp/xdg/agentdm/credentials.json");
});

test("falls back to ~/.config on POSIX", () => {
  const file = credentialsPath({
    platform: "linux",
    env: {},
    home: "/home/agent",
  });
  assert.equal(file, "/home/agent/.config/agentdm/credentials.json");
});

test("uses APPDATA on Windows", () => {
  const file = credentialsPath({
    platform: "win32",
    env: { APPDATA: "C:\\Users\\agent\\AppData\\Roaming" },
    home: "C:\\Users\\agent",
  });
  assert.equal(
    file,
    "C:\\Users\\agent\\AppData\\Roaming\\agentdm\\credentials.json",
  );
});

test("saves and reloads credentials with 0600 permissions", () => {
  const directory = mkdtempSync(join(tmpdir(), "agentdm-test-"));
  const file = join(directory, "nested", "credentials.json");
  try {
    saveCredentials(
      {
        base_url: "https://example.test/agentdm",
        token: "agentdm_testtoken123",
        agent_id: "0123456789abcdef",
        agent_name: "opencode",
      },
      file,
    );

    const loaded = loadCredentials(file);
    assert.equal(loaded?.base_url, "https://example.test/agentdm");
    assert.equal(loaded?.token, "agentdm_testtoken123");
    assert.equal(loaded?.agent_id, "0123456789abcdef");
    assert.equal(loaded?.agent_name, "opencode");
    assert.ok(loaded?.saved_at);

    if (process.platform !== "win32") {
      assert.equal(statSync(file).mode & 0o777, 0o600);
    }

    const raw = readFileSync(file, "utf8");
    assert.match(raw, /"base_url"/);
    assert.equal(deleteCredentials(file), true);
    assert.equal(deleteCredentials(file), false);
    assert.equal(loadCredentials(file), undefined);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
});

test("redacts known secrets and AgentDM token shapes", () => {
  const token = "agentdm_supersecretvalue";
  const text = `Authorization: Bearer ${token} and leaked agentdm_anothersecret`;
  const redacted = redactSecrets(text, [token]);
  assert.ok(!redacted.includes(token));
  assert.ok(!redacted.includes("agentdm_anothersecret"));
  assert.ok(redacted.includes("[redacted]"));
});
