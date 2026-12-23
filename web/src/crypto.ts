// Upload protocol v1. See docs/PROTOCOL.md before changing anything here.
import { argon2idAsync } from "@noble/hashes/argon2.js";

export const CHUNK_SIZE = 8 * 1024 * 1024;
const NONCE = 12;
const META_PLAIN = 4096;
// Memory in KiB. Changing any of these breaks existing links.
const ARGON2 = { t: 3, m: 65536, p: 1, dkLen: 32 };

export type Bytes = Uint8Array<ArrayBuffer>;
export type Keys = { content: CryptoKey; meta: CryptoKey; access: string };
export type Meta = {
  name: string;
  size: number;
  title?: string;
  description?: string;
  /** The sender says the file may be malicious. */
  malware?: boolean;
  /** SHA-256 or SHA-512 the sender expects, in lowercase hex. */
  hash?: string;
};

const text = new TextEncoder();

export const randomBytes = (n: number): Bytes => crypto.getRandomValues(new Uint8Array(n));

export const toBase64url = (b: Bytes): string => b.toBase64({ alphabet: "base64url", omitPadding: true });

/** Decodes a 32-byte secret from a link, or returns null if it is not one. */
export function parseSecret(s: string): Bytes | null {
  try {
    // 32 bytes need one "=" of padding, which links leave out and strict decoding requires.
    const b = Uint8Array.fromBase64(`${s}=`, { alphabet: "base64url", lastChunkHandling: "strict" });
    return b.length === 32 ? b : null;
  } catch {
    return null;
  }
}

export async function hashToken(token: string): Promise<string> {
  return toBase64url(new Uint8Array(await crypto.subtle.digest("SHA-256", text.encode(token))));
}

/**
 * With a password, every key also depends on it, including the access token. Someone who has only
 * the link must therefore guess through the server, where attempts are limited.
 */
export async function deriveKeys(secret: Bytes, password = ""): Promise<Keys> {
  if (!password) return expand(secret, "qwa-up/v1");
  const salt = await hkdf(secret, "qwa-up/v1/password-salt", 16);
  const stretched = await argon2idAsync(text.encode(password.normalize("NFC")), salt, ARGON2);
  const both = new Uint8Array(64);
  both.set(secret);
  both.set(stretched, 32);
  return expand(both, "qwa-up/v1/password");
}

async function hkdf(input: Bytes, info: string, length: number): Promise<Bytes> {
  const base = await crypto.subtle.importKey("raw", input, "HKDF", false, ["deriveBits"]);
  const params = { name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: text.encode(info) };
  return new Uint8Array(await crypto.subtle.deriveBits(params, base, length * 8));
}

async function expand(input: Bytes, prefix: string): Promise<Keys> {
  const base = await crypto.subtle.importKey("raw", input, "HKDF", false, ["deriveKey"]);
  const params = (use: string) =>
    ({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: text.encode(`${prefix}/${use}`) });
  const aes = (use: string) =>
    crypto.subtle.deriveKey(params(use), base, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
  const [content, meta, access] = await Promise.all([
    aes("content"), aes("meta"), hkdf(input, `${prefix}/access`, 32),
  ]);
  return { content, meta, access: toBase64url(access) };
}

/** 20 characters from a 32-character set without lookalikes: 100 bits. */
export function makePassword(): string {
  const set = "abcdefghjkmnpqrstuvwxyz023456789";
  const chars = Array.from(randomBytes(20), (b) => set[b % 32]).join("");
  return chars.match(/.{5}/g)!.join("-");
}

async function seal(key: CryptoKey, aad: string, plain: Bytes): Promise<Bytes> {
  const iv = randomBytes(NONCE);
  const sealed = await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: text.encode(aad) }, key, plain);
  const out = new Uint8Array(NONCE + sealed.byteLength);
  out.set(iv);
  out.set(new Uint8Array(sealed), NONCE);
  return out;
}

async function open(key: CryptoKey, aad: string, sealed: Bytes): Promise<Bytes> {
  return new Uint8Array(await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: sealed.subarray(0, NONCE), additionalData: text.encode(aad) }, key, sealed.subarray(NONCE)));
}

export const chunkCount = (size: number): number => Math.max(1, Math.ceil(size / CHUNK_SIZE));
const chunkAad = (index: number, size: number) => `qwa-up/v1/chunk/${index}/${chunkCount(size)}/${size}`;

export const encryptChunk = (keys: Keys, index: number, size: number, plain: Bytes) =>
  seal(keys.content, chunkAad(index, size), plain);
export const decryptChunk = (keys: Keys, index: number, size: number, sealed: Bytes) =>
  open(keys.content, chunkAad(index, size), sealed);

export async function encryptMeta(keys: Keys, meta: Meta): Promise<Bytes> {
  const json = text.encode(JSON.stringify(meta));
  if (json.length > META_PLAIN - 4) throw new Error("details too long");
  const plain = new Uint8Array(META_PLAIN);
  new DataView(plain.buffer).setUint32(0, json.length);
  plain.set(json, 4);
  return seal(keys.meta, "qwa-up/v1/meta", plain);
}

export async function decryptMeta(keys: Keys, sealed: Bytes): Promise<Meta> {
  const plain = await open(keys.meta, "qwa-up/v1/meta", sealed);
  const length = new DataView(plain.buffer).getUint32(0);
  const meta: unknown = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(plain.subarray(4, 4 + length)));
  const { name, size, title, description, malware, hash } = meta as Partial<Meta>;
  const optional = (v: unknown, type: string) => v === undefined || typeof v === type;
  if (typeof name !== "string" || !Number.isSafeInteger(size) || size! < 0 || !optional(title, "string") ||
    !optional(description, "string") || !optional(malware, "boolean") || !optional(hash, "string") ||
    (hash !== undefined && !/^([0-9a-f]{64}|[0-9a-f]{128})$/.test(hash))) throw new Error("bad metadata");
  return {
    name, size: size!, ...(title !== undefined && { title }), ...(description !== undefined && { description }),
    ...(malware !== undefined && { malware }), ...(hash !== undefined && { hash }),
  };
}

/** Removes control characters and text-direction tricks from the sender's words, keeping new lines. */
export const cleanText = (s: string): string => s.replace(/(?!\n)\p{Cc}|[\u061C\u200E\u200F\u202A-\u202E\u2066-\u2069]/gu, "").trim();

/** Replaces path separators, control characters and text-direction tricks such as "exe.gpj" lookalikes. */
export function safeName(name: string): string {
  const clean = name.replace(/[\p{Cc}\p{Cf}\u2028\u2029\\/:*?"<>|]/gu, "_").replace(/^[. ]+|[. ]+$/g, "");
  return clean || "file";
}
