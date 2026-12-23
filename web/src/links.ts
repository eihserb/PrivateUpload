/** Finds the file ID in a share link, delete link or bare ID. Anything after # is dropped. */
export function findId(text: string): string | null {
  const before = text.trim().split("#")[0]!;
  return /^(?:https?:\/\/[^/\s]+\/(?:d\/)?)?([A-Za-z0-9_-]{22})\/?$/.exec(before)?.[1] ?? null;
}

/** Removes keys from any links inside free text. */
export const stripSecrets = (text: string): string => text.replace(/#[A-Za-z0-9_-]{16,}/g, "");
