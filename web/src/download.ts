import { ApiError, call, explain, retrying } from "./api.ts";
import { chunkCount, decryptChunk, decryptMeta, deriveKeys, parseSecret, safeName, type Bytes, type Keys, type Meta } from "./crypto.ts";
import { el, formatDate, formatSize, progress, show, warnBeforeLeaving } from "./ui.ts";

type Info = { size: number; meta: string; downloads_left: number; expires_at: string };

const id = location.pathname.slice(1);
const button = el<HTMLButtonElement>("download");
el<HTMLAnchorElement>("report-link").href = `/report#${id}`;
const message = el("message");
let secret: Bytes;
let keys: Keys;
let meta: Meta;
// Kept between attempts so a retry continues the same download instead of using another.
let session = "";
const parts: Blob[] = [];

function stop(title: string, detail: string): void {
  el("stopped-title").textContent = title;
  el("stopped-text").textContent = detail;
  show("stopped");
}

const isError = (e: unknown, code: string) => e instanceof ApiError && e.code === code;

async function load(): Promise<void> {
  const parsed = parseSecret(location.hash.slice(1));
  if (!parsed) return stop("This link is incomplete", "Part of the link after the # is missing. Ask the sender to copy the whole link again.");
  secret = parsed;
  keys = await deriveKeys(secret);
  try {
    await ready(await getInfo(keys));
  } catch (e) {
    if (isError(e, "password_required")) return show("locked");
    const text = explain(e);
    return isError(e, "gone")
      ? stop(text, "This file was downloaded, expired or deleted, or the link has a mistake in it.")
      : stop("The file couldn't be loaded", text);
  }
}

const getInfo = async (k: Keys): Promise<Info> =>
  await (await call("GET", `/files/${id}`, { token: k.access })).json() as Info;

el("unlock").addEventListener("submit", async (event) => {
  event.preventDefault();
  const field = el<HTMLInputElement>("password");
  const submit = el<HTMLButtonElement>("unlock-button");
  const note = el("unlock-message");
  if (!field.value || submit.disabled) return;
  submit.disabled = true;
  submit.textContent = "Checking";
  note.textContent = "";
  try {
    const tried = await deriveKeys(secret, field.value);
    const info = await getInfo(tried);
    keys = tried;
    field.value = "";
    await ready(info);
  } catch (e) {
    note.textContent = isError(e, "gone") ? "Wrong key. Try again." : explain(e);
    // The file may have gone while the password was being typed.
    if (isError(e, "gone")) await getInfo(await deriveKeys(secret)).catch((e2) => { if (isError(e2, "gone")) void load(); });
    field.select();
  } finally {
    submit.disabled = false;
    submit.textContent = "Unlock";
  }
});

async function ready(info: Info): Promise<void> {
  try {
    meta = await decryptMeta(keys, Uint8Array.fromBase64(info.meta));
    if (meta.size !== info.size) throw new Error("size mismatch");
  } catch {
    return stop("This file can't be trusted", "Its details don't match the link, so it may have been altered. Don't download it.");
  }
  el("name").textContent = safeName(meta.name);
  el("size").textContent = formatSize(meta.size);
  el("left").textContent = info.downloads_left === 1 ? "1. The file is deleted after this download." : String(info.downloads_left);
  el("expires").textContent = formatDate(info.expires_at);
  show("ready", false);
}

async function fetchAll(): Promise<void> {
  if (!session) {
    session = (await (await call("POST", `/files/${id}/downloads`, { token: keys.access })).json() as { session: string }).session;
  }
  let done = parts.reduce((sum, p) => sum + p.size, 0);
  for (let n = parts.length; n < chunkCount(meta.size); n++) {
    const sealed = await retrying(async () => {
      const res = await call("GET", `/files/${id}/chunks/${n}`, { token: session });
      return new Uint8Array(await res.arrayBuffer());
    });
    const part = new Blob([await decryptChunk(keys, n, meta.size, sealed)]);
    parts.push(part);
    done += part.size;
    progress(done, meta.size, "Received and decrypted");
  }
  if (done !== meta.size) throw new Error("size mismatch");
}

let url = "";
function save(): void {
  // A generic type means the browser saves the file and never opens it.
  url ||= URL.createObjectURL(new Blob(parts, { type: "application/octet-stream" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = safeName(meta.name);
  a.click();
}

button.addEventListener("click", async () => {
  message.textContent = "";
  progress(0, meta.size, "Received and decrypted");
  show("working");
  warnBeforeLeaving(true);
  try {
    await fetchAll();
  } catch (e) {
    if (e instanceof DOMException && e.name === "OperationError")
      return stop("This file failed its integrity check", "The contents were damaged or altered, so nothing was saved.");
    message.textContent = explain(e);
    if (session) button.textContent = "Continue download";
    show("ready", false);
    return button.focus();
  } finally {
    warnBeforeLeaving(false);
  }
  save();
  show("done");
  // If this fails, the server deletes the file when the session runs out.
  await retrying(() => call("POST", `/files/${id}/finish`, { token: session })).catch(() => {});
});
el("save-again").addEventListener("click", save);
addEventListener("hashchange", () => location.reload());

void load().catch(() => stop("This browser isn't supported", "Update your browser, then open the link again."));
