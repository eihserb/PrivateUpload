import { call, explain } from "./api.ts";
import { parseSecret } from "./crypto.ts";
import { el, show } from "./ui.ts";

const id = location.pathname.split("/").pop()!;
const token = location.hash.slice(1);
const button = el<HTMLButtonElement>("delete");

if (!parseSecret(token)) {
  el("message").textContent = "This delete link is incomplete. Copy the whole link and try again.";
  button.disabled = true;
}
button.addEventListener("click", async () => {
  button.disabled = true;
  try {
    await call("DELETE", `/files/${id}`, { token });
    show("done");
  } catch (e) {
    const text = explain(e);
    el("message").textContent = text.startsWith("Gone") ? "There's no file to delete. It's already gone, or the link is wrong." : text;
    button.disabled = false;
  }
});
