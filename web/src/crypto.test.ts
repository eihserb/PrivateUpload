import assert from "node:assert/strict";
import { createDecipheriv, hkdfSync } from "node:crypto";
import { test } from "node:test";
import {
  CHUNK_SIZE, chunkCount, decryptChunk, decryptMeta, deriveKeys, encryptChunk, encryptMeta,
  parseSecret, randomBytes, safeName, toBase64url,
} from "./crypto.ts";

const secret = randomBytes(32);
const keys = await deriveKeys(secret);
const size = CHUNK_SIZE * 2 + 5;
const plain = new TextEncoder().encode("hello");

test("chunk round trip, with a new nonce every time", async () => {
  const a = await encryptChunk(keys, 2, size, plain);
  const b = await encryptChunk(keys, 2, size, plain);
  assert.equal(a.length, plain.length + 28);
  assert.notDeepEqual(a.subarray(0, 12), b.subarray(0, 12));
  assert.deepEqual(await decryptChunk(keys, 2, size, a), plain);
});

test("rejects moved, resized, corrupted, cut and foreign chunks", async () => {
  const sealed = await encryptChunk(keys, 1, size, plain);
  await assert.rejects(decryptChunk(keys, 0, size, sealed));
  await assert.rejects(decryptChunk(keys, 1, size - 1, sealed));
  await assert.rejects(decryptChunk(keys, 1, size, sealed.slice(0, -1)));
  await assert.rejects(decryptChunk(await deriveKeys(randomBytes(32)), 1, size, sealed));
  for (const i of [0, 12, sealed.length - 1]) {
    const bad = sealed.slice();
    bad[i]! ^= 1;
    await assert.rejects(decryptChunk(keys, 1, size, bad));
  }
});

test("metadata round trip has a fixed size and rejects tampering", async () => {
  const short = await encryptMeta(keys, { name: "a", size: 0 });
  const long = await encryptMeta(keys, { name: "ü".repeat(255), size });
  assert.equal(short.length, 4096 + 28);
  assert.equal(long.length, short.length);
  assert.deepEqual(await decryptMeta(keys, long), { name: "ü".repeat(255), size });
  long[50]! ^= 1;
  await assert.rejects(decryptMeta(keys, long));
  await assert.rejects(encryptMeta(keys, { name: "a".repeat(5000), size }));
});

test("matches an independent implementation of the written protocol", async () => {
  const derive = (use: string) => Buffer.from(hkdfSync("sha256", secret, "", `qwa-up/v1/${use}`, 32));
  assert.equal(keys.access, derive("access").toString("base64url"));
  const sealed = Buffer.from(await encryptChunk(keys, 0, 5, plain));
  const d = createDecipheriv("aes-256-gcm", derive("content"), sealed.subarray(0, 12));
  d.setAAD(Buffer.from("qwa-up/v1/chunk/0/1/5"));
  d.setAuthTag(sealed.subarray(-16));
  assert.equal(Buffer.concat([d.update(sealed.subarray(12, -16)), d.final()]).toString(), "hello");
});

test("chunk counts at the edges", () => {
  assert.deepEqual([0, 1, CHUNK_SIZE, CHUNK_SIZE + 1].map(chunkCount), [1, 1, 1, 2]);
});

test("link secrets", () => {
  assert.deepEqual(parseSecret(toBase64url(secret)), secret);
  for (const bad of ["", "abc", "!".repeat(43), toBase64url(randomBytes(31))]) assert.equal(parseSecret(bad), null);
});

test("filenames are made safe", () => {
  assert.equal(safeName("report.pdf"), "report.pdf");
  assert.equal(safeName("photo\u202Egpj.exe"), "photo_gpj.exe");
  assert.equal(safeName("../../etc/passwd"), "_.._etc_passwd");
  assert.equal(safeName(" .. "), "file");
});
