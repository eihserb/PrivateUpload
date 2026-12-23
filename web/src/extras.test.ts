import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { test } from "node:test";
import decodeQR from "qr/decode.js";
import { cleanText, decryptMeta, deriveKeys, encryptMeta, randomBytes, type Meta } from "./crypto.ts";
import { hashBlob, parseHash } from "./hash.ts";
import { qrPath } from "./qr.ts";

test("hashes match Node's across piece boundaries", async () => {
  for (const size of [0, 1, 8 * 1024 * 1024, 8 * 1024 * 1024 + 5]) {
    const data = Buffer.alloc(size, "qwa");
    for (const [ours, theirs] of [["SHA-256", "sha256"], ["SHA-512", "sha512"]] as const)
      assert.equal(await hashBlob(ours, new Blob([data])), createHash(theirs).update(data).digest("hex"));
  }
});

test("reads hashes as people paste them", () => {
  const a = "Ab".repeat(32), b = "0f".repeat(64);
  for (const s of [a, ` ${a}\n`, `sha256:${a}`, `SHA-256 = ${a}`, `${a}  file.iso`])
    assert.deepEqual(parseHash(s), { algorithm: "SHA-256", hex: a.toLowerCase() });
  assert.deepEqual(parseHash(b), { algorithm: "SHA-512", hex: b });
  for (const s of ["", "abc", a.slice(1), `${a}0`, "g".repeat(64)]) assert.equal(parseHash(s), null);
});

test("optional details survive encryption and bad ones are refused", async () => {
  const keys = await deriveKeys(randomBytes(32));
  const full: Meta = { name: "a", size: 5, title: "Holiday 🏖", description: "two\nlines", malware: true, hash: "ab".repeat(32) };
  assert.deepEqual(await decryptMeta(keys, await encryptMeta(keys, full)), full);
  assert.deepEqual(await decryptMeta(keys, await encryptMeta(keys, { name: "a", size: 5 })), { name: "a", size: 5 });
  for (const bad of [{ title: 5 }, { description: {} }, { malware: "false" }, { hash: "nope" }, { hash: 1 }])
    await assert.rejects(decryptMeta(keys, await encryptMeta(keys, { name: "a", size: 5, ...bad } as unknown as Meta)));
  // The longest text the form allows still fits, in the widest characters.
  await encryptMeta(keys, { name: "字".repeat(255), size: 5, title: "字".repeat(80), description: "字".repeat(500), malware: true, hash: "a".repeat(128) });
});

test("text from the sender cannot reorder or hide itself", () => {
  assert.equal(cleanText("safe\u202Egpj.exe\u0007 \u{1F468}\u200D\u{1F469}\nnext"), "safegpj.exe \u{1F468}\u200D\u{1F469}\nnext");
});

test("QR codes scan back to the exact link", () => {
  for (const text of [`https://up.qwa.lol/${"A-_z".repeat(6).slice(2)}#${"x4a-_".repeat(9).slice(2)}`, "https://up.qwa.lol/"]) {
    const { path, width } = qrPath(text);
    const scale = 4, side = width * scale;
    const data = new Uint8Array(side * side * 4).fill(255);
    for (const [, x, y] of path.matchAll(/M(\d+) (\d+)h1v1h-1z/g))
      for (let i = 0; i < scale; i++) for (let j = 0; j < scale; j++)
        data.fill(0, ((Number(y) * scale + i) * side + Number(x) * scale + j) * 4, ((Number(y) * scale + i) * side + Number(x) * scale + j) * 4 + 3);
    assert.equal(decodeQR({ width: side, height: side, data }), text);
  }
});
