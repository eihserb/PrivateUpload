import { call, explain } from "./api.ts";
import { findId, stripSecrets } from "./links.ts";
import { el, show } from "./ui.ts";

const link = el<HTMLInputElement>("link");
const message = el("message");
const button = el<HTMLButtonElement>("send");

link.value = findId(location.hash.slice(1)) ?? "";
// Remove the key as soon as a full link is pasted, so it is never even on screen for long.
link.addEventListener("input", () => { link.value = findId(link.value) ?? link.value; });

el("report").addEventListener("submit", async (event) => {
  event.preventDefault();
  const id = findId(link.value);
  const reason = document.querySelector<HTMLInputElement>("input[name=reason]:checked")?.value;
  message.textContent = !id ? "That doesn't look like one of our links. Paste the link to the file." : !reason ? "Choose a reason." : "";
  if (!id || !reason) return;
  button.disabled = true;
  try {
    await call("POST", "/reports", { json: { id, reason, details: stripSecrets(el<HTMLTextAreaElement>("details").value) } });
    show("done");
  } catch (e) {
    message.textContent = explain(e);
    button.disabled = false;
  }
});
