// Upload protocol v1. See docs/PROTOCOL.md before changing anything here.

export const CHUNK_SIZE = 8 * 1024 * 1024;
const NONCE = 12;
const META_PLAIN = 4096;

export type Bytes = Uint8Array<ArrayBuffer>;
export type Keys = { content: CryptoKey; meta: CryptoKey; access: string };
export type Meta = { name: string; size: number };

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

export async function deriveKeys(secret: Bytes): Promise<Keys> {
  const base = await crypto.subtle.importKey("raw", secret, "HKDF", false, ["deriveKey", "deriveBits"]);
  const params = (use: string) =>
    ({ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(0), info: text.encode(`qwa-up/v1/${use}`) });
  const aes = (use: string) =>
    crypto.subtle.deriveKey(params(use), base, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
  const [content, meta, access] = await Promise.all([
    aes("content"), aes("meta"), crypto.subtle.deriveBits(params("access"), base, 256),
  ]);
  return { content, meta, access: toBase64url(new Uint8Array(access)) };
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
  if (json.length > META_PLAIN - 4) throw new Error("filename too long");
  const plain = new Uint8Array(META_PLAIN);
  new DataView(plain.buffer).setUint32(0, json.length);
  plain.set(json, 4);
  return seal(keys.meta, "qwa-up/v1/meta", plain);
}

export async function decryptMeta(keys: Keys, sealed: Bytes): Promise<Meta> {
  const plain = await open(keys.meta, "qwa-up/v1/meta", sealed);
  const length = new DataView(plain.buffer).getUint32(0);
  const meta: unknown = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(plain.subarray(4, 4 + length)));
  const { name, size } = meta as Partial<Meta>;
  if (typeof name !== "string" || !Number.isSafeInteger(size) || size! < 0) throw new Error("bad metadata");
  return { name, size: size! };
}

/** Replaces path separators, control characters and text-direction tricks such as "exe.gpj" lookalikes. */
export function safeName(name: string): string {
  const clean = name.replace(/[\p{Cc}\p{Cf}\u2028\u2029\\/:*?"<>|]/gu, "_").replace(/^[. ]+|[. ]+$/g, "");
  return clean || "file";
}
