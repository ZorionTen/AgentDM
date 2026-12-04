// Unit test for terminal QR rendering.
import test from "node:test";
import assert from "node:assert/strict";
import { renderQR } from "../dist/qr.js";

test("renders a URL as UTF-8 QR blocks without ANSI escapes", async () => {
  const qr = await renderQR("https://t.me/AgentDMbot?start=pair_ABCDEFGH");

  assert.ok(qr.length > 0);
  assert.match(qr, /[█▀▄]/);
  assert.ok(!qr.includes("\x1b"));
});
