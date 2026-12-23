import assert from "node:assert/strict";
import { test } from "node:test";
import { findId, stripSecrets } from "./links.ts";

const id = "AbC_-6789012345678901x";
const key = "k".repeat(43);

test("finds the ID and drops the key", () => {
  for (const ok of [id, ` ${id} `, `https://up.qwa.lol/${id}#${key}`, `http://localhost:8091/${id}`, `https://up.qwa.lol/d/${id}#${key}`])
    assert.equal(findId(ok), id);
  for (const bad of ["", "hello", `${id}x`, `https://up.qwa.lol/a/b/${id}`, "https://up.qwa.lol/", key]) assert.equal(findId(bad), null);
});

test("removes keys from free text", () => {
  assert.equal(stripSecrets(`see https://up.qwa.lol/${id}#${key}, item #42`), `see https://up.qwa.lol/${id}, item #42`);
});
