export function el<T extends HTMLElement>(id: string): T {
  const found = document.getElementById(id);
  if (!found) throw new Error(`missing #${id}`);
  return found as T;
}

/** Shows one section and hides the others. Moves focus so screen readers follow. */
export function show(id: string, focus = true): void {
  for (const s of document.querySelectorAll<HTMLElement>("[data-view]")) s.hidden = s.id !== id;
  if (focus) el(id).querySelector<HTMLElement>("h1, h2")?.focus();
}

export function formatSize(bytes: number): string {
  const units = ["bytes", "KiB", "MiB", "GiB"];
  let i = 0;
  while (bytes >= 1024 && i < 3) { bytes /= 1024; i++; }
  return `${i ? bytes.toFixed(1) : bytes} ${units[i]}`;
}

export const formatDate = (d: string): string =>
  new Date(d).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

export function progress(done: number, total: number, label: string): void {
  el<HTMLProgressElement>("bar").value = total ? done / total : 1;
  el("progress-text").textContent = `${label} ${formatSize(done)} of ${formatSize(total)}`;
}

let leaving = false;
export function warnBeforeLeaving(on: boolean): void {
  if (on !== leaving) (on ? addEventListener : removeEventListener)("beforeunload", stay);
  leaving = on;
}
const stay = (e: Event) => e.preventDefault();

export function enableCopyButtons(): void {
  for (const b of document.querySelectorAll<HTMLButtonElement>("[data-copy]"))
    b.addEventListener("click", async () => {
      const field = el<HTMLInputElement>(b.dataset["copy"]!);
      try {
        await navigator.clipboard.writeText(field.value);
        el("copied").textContent = "Copied.";
      } catch {
        field.select();
        el("copied").textContent = "Your browser blocked copying. The text is selected, so copy it by hand.";
      }
    });
}
