import { call, explain, retrying } from "./api.ts";
import {
  CHUNK_SIZE, chunkCount, cleanText, deriveKeys, encryptChunk, encryptMeta, hashToken, makePassword, randomBytes, safeName, toBase64url,
} from "./crypto.ts";
import { newHash, parseHash } from "./hash.ts";
import { hashPanel } from "./hashpanel.ts";
import { drawQR } from "./qr.ts";
import { el, enableCopyButtons, formatDate, formatSize, progress, show, warnBeforeLeaving } from "./ui.ts";

const MAX_BYTES = 1024 ** 3;
const input = el<HTMLInputElement>("file");
const drop = el("drop");
const start = el<HTMLButtonElement>("start");
const message = el("message");
const password = el<HTMLInputElement>("password");
const title = el<HTMLInputElement>("title");
const description = el<HTMLTextAreaElement>("description");
const expected = el<HTMLInputElement>("expected");
const malware = el<HTMLInputElement>("malware");
class HashMismatch extends Error {}
let sha256 = "";
let file: File | null = null;
let running: AbortController | null = null;

function choose(files: FileList | null | undefined): void {
  if (!files?.length || running) return;
  message.textContent = "";
  file = null;
  if (files.length > 1) message.textContent = "Choose one file at a time. To send several, zip them first.";
  else if (files[0]!.size > MAX_BYTES) message.textContent = `That file is ${formatSize(files[0]!.size)}. The limit is 1 GiB.`;
  else file = files[0]!;
  el("chosen").textContent = file ? `${safeName(file.name)} (${formatSize(file.size)})` : "No file chosen";
  start.disabled = !file;
}

async function upload(f: File, pass: string, signal: AbortSignal) {
  const secret = randomBytes(32);
  const deleteToken = toBase64url(randomBytes(32));
  const keys = await deriveKeys(secret, pass);
  signal.throwIfAborted();
  const given = parseHash(expected.value);
  const about = { title: cleanText(title.value), description: cleanText(description.value) };
  const meta = await encryptMeta(keys, {
    name: f.name, size: f.size,
    ...(about.title && { title: about.title }), ...(about.description && { description: about.description }),
    ...(malware.checked && { malware: true }), ...(given && { hash: given.hex }),
  });
  const hash = newHash("SHA-256");
  const second = given?.algorithm === "SHA-512" ? newHash("SHA-512") : null;
  const created = await (await call("POST", "/uploads", {
    signal,
    json: {
      size: f.size,
      meta: meta.toBase64(),
      access_hash: await hashToken(keys.access),
      ...(pass && { link_hash: await hashToken((await deriveKeys(secret)).access) }),
      delete_hash: await hashToken(deleteToken),
      max_downloads: Number(el<HTMLSelectElement>("downloads").value),
      ttl_seconds: Number(el<HTMLSelectElement>("lifetime").value),
    },
  })).json() as { id: string; upload_token: string };
  const { id, upload_token: token } = created;

  try {
    for (let n = 0; n < chunkCount(f.size); n++) {
      const from = n * CHUNK_SIZE;
      const plain = new Uint8Array(await f.slice(from, from + CHUNK_SIZE).arrayBuffer());
      hash.update(plain);
      second?.update(plain);
      const sealed = await encryptChunk(keys, n, f.size, plain);
      await retrying(() => call("PUT", `/uploads/${id}/chunks/${n}`, { token, body: sealed, signal }), signal);
      progress(from + plain.length, f.size, "Encrypted and sent");
    }
    sha256 = hash.digest().toHex();
    // Nobody can download the file until it is completed, so a wrong file never goes out.
    if (given && given.hex !== (second ? second.digest().toHex() : sha256)) throw new HashMismatch();
    const done = await (await call("POST", `/uploads/${id}/complete`, { token, signal })).json() as { expires_at: string };
    return {
      share: `${location.origin}/${id}#${toBase64url(secret)}`,
      remove: `${location.origin}/d/${id}#${deleteToken}`,
      expires: done.expires_at,
    };
  } catch (e) {
    // Free the space now rather than waiting for cleanup.
    void call("DELETE", `/files/${id}`, { token: deleteToken }).catch(() => {});
    throw e;
  }
}

input.addEventListener("change", () => choose(input.files));
for (const type of ["dragover", "drop"]) addEventListener(type, (e) => e.preventDefault());
drop.addEventListener("dragover", () => drop.classList.add("over"));
drop.addEventListener("dragleave", () => drop.classList.remove("over"));
drop.addEventListener("drop", (e) => {
  drop.classList.remove("over");
  choose(e.dataTransfer?.files);
});

function describePassword(): void {
  const n = password.value.length;
  el("strength").textContent = n === 0 ? "" : n < 8 ? "Very easy to guess. Use at least 12 characters."
    : n < 12 ? "Could be guessed. Longer is safer." : "Good length. Avoid names, dates and common phrases.";
}
password.addEventListener("input", describePassword);
el("reveal").addEventListener("click", () => {
  const hidden = password.type === "password";
  password.type = hidden ? "text" : "password";
  el("reveal").textContent = hidden ? "Hide" : "Show";
});
el("generate").addEventListener("click", () => {
  password.value = makePassword();
  password.type = "text";
  el("reveal").textContent = "Hide";
  el("strength").textContent = "Strong. Copy it from here or from the next page.";
});

start.addEventListener("click", async () => {
  if (!file || running) return;
  if (expected.value.trim() && !parseHash(expected.value)) {
    message.textContent = "The expected hash isn't a SHA-256 or SHA-512 hash. Check it, or clear the box.";
    el<HTMLDetailsElement>("extras").open = true;
    return expected.focus();
  }
  running = new AbortController();
  message.textContent = "";
  progress(0, file.size, "Encrypted and sent");
  show("working");
  warnBeforeLeaving(true);
  try {
    const links = await upload(file, password.value, running.signal);
    el("password-field").hidden = !password.value;
    el<HTMLInputElement>("used-password").value = password.value;
    el<HTMLInputElement>("share").value = links.share;
    el<HTMLInputElement>("remove").value = links.remove;
    hashes.reset();
    el("done-malware").hidden = !malware.checked;
    const downloads = Number(el<HTMLSelectElement>("downloads").value);
    el("rules").textContent =
      `Deleted after ${downloads === 1 ? "one download" : `${downloads} downloads`} or on ${formatDate(links.expires)}, whichever comes first.`;
    show("done");
  } catch (e) {
    message.textContent = running.signal.aborted ? "Upload cancelled." : e instanceof HashMismatch
      ? "This file doesn't match the hash you expected, so the upload was cancelled and nothing was shared. Check you have the right file and hash." : e instanceof DOMException && e.name === "NotReadableError"
      ? "Your browser couldn't read that file. It may have moved or changed. Choose it again." : explain(e);
    show("choose", false);
    start.focus();
  } finally {
    running = null;
    warnBeforeLeaving(false);
  }
});

el("cancel").addEventListener("click", () => running?.abort());
el("again").addEventListener("click", () => location.reload());
malware.addEventListener("change", () => { el("malware-note").hidden = !malware.checked; });
el("show-qr").addEventListener("click", () => {
  const box = el("qr");
  box.hidden = !box.hidden;
  el("show-qr").textContent = box.hidden ? "Show QR code" : "Hide QR code";
  el("show-qr").setAttribute("aria-expanded", String(!box.hidden));
  if (!box.hidden) drawQR(el("qr-code"), el<HTMLInputElement>("share").value, "QR code of the share link");
});
const hashes = hashPanel(() => file!, () => sha256);
enableCopyButtons();
