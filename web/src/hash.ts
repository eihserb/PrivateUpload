import { sha256, sha512 } from "@noble/hashes/sha2.js";

export type Algorithm = "SHA-256" | "SHA-512";
const hashers = { "SHA-256": sha256, "SHA-512": sha512 };
const STEP = 8 * 1024 * 1024;

export const newHash = (algorithm: Algorithm) => hashers[algorithm].create();

/** Hashes a file in pieces, so its size does not matter. */
export async function hashBlob(algorithm: Algorithm, blob: Blob, step: (done: number) => void = () => {}): Promise<string> {
  const hash = newHash(algorithm);
  for (let from = 0; from < blob.size; from += STEP) {
    hash.update(new Uint8Array(await blob.slice(from, from + STEP).arrayBuffer()));
    step(Math.min(from + STEP, blob.size));
  }
  return hash.digest().toHex();
}

/** Reads a pasted hash, allowing spaces, capitals, a "sha256:" prefix and a trailing filename. */
export function parseHash(text: string): { algorithm: Algorithm; hex: string } | null {
  const hex = text.trim().toLowerCase().replace(/^sha-?(256|512)\s*[:=]\s*/, "").split(/\s/)[0]!;
  if (!/^[0-9a-f]+$/.test(hex)) return null;
  return hex.length === 64 ? { algorithm: "SHA-256", hex } : hex.length === 128 ? { algorithm: "SHA-512", hex } : null;
}
