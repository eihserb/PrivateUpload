import { hashBlob, parseHash } from "./hash.ts";
import { el } from "./ui.ts";

/** Runs the "File hashes" section. SHA-512 is slow, so it is only worked out when asked for. */
export function hashPanel(blob: () => Blob, sha256: () => string): { reset(): void } {
  const row = el<HTMLInputElement>("sha512");
  const work = el<HTMLButtonElement>("work-sha512");
  const result = el("compare-result");
  const field = el<HTMLInputElement>("compare");
  let sha512: Promise<string> | null = null;

  const getSha512 = () => sha512 ??= (async () => {
    work.disabled = true;
    try {
      const size = blob().size;
      const hex = await hashBlob("SHA-512", blob(), (done) => { work.textContent = `${Math.floor(100 * done / size)}%`; });
      row.value = hex;
      work.hidden = true;
      el("copy-sha512").hidden = false;
      return hex;
    } catch (e) {
      sha512 = null;
      throw e;
    } finally {
      work.disabled = false;
      work.textContent = "Calculate";
    }
  })();

  const unreadable = "Your browser couldn't read the file again. It may have moved or changed.";
  work.addEventListener("click", () => void getSha512().catch(() => { result.textContent = unreadable; }));
  field.addEventListener("input", () => { result.textContent = ""; });
  el("compare-form").addEventListener("submit", async (event) => {
    event.preventDefault();
    const given = parseHash(field.value);
    if (!given) { result.textContent = "That isn't a SHA-256 or SHA-512 hash. They have 64 or 128 characters, using 0-9 and a-f."; return; }
    result.textContent = "Checking";
    try {
      const ours = given.algorithm === "SHA-256" ? sha256() : await getSha512();
      result.textContent = ours === given.hex ? `Match. This is the same file (${given.algorithm}).`
        : `No match. This is not the file that ${given.algorithm} hash belongs to.`;
    } catch {
      result.textContent = unreadable;
    }
  });
  return { reset() { el<HTMLInputElement>("sha256").value = sha256(); } };
}
