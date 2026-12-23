export class ApiError extends Error {
  code: string;
  constructor(code: string) {
    super(code);
    this.code = code;
  }
}

type Options = { token?: string; json?: unknown; body?: BodyInit; signal?: AbortSignal };

export async function call(method: string, path: string, o: Options = {}): Promise<Response> {
  const headers: Record<string, string> = {};
  if (o.token) headers["Authorization"] = `Bearer ${o.token}`;
  if (o.json) headers["Content-Type"] = "application/json";
  let res: Response;
  try {
    res = await fetch(`/api/v1${path}`, { method, headers, body: o.json ? JSON.stringify(o.json) : o.body, signal: o.signal });
  } catch (e) {
    if (o.signal?.aborted) throw e;
    throw new ApiError("offline");
  }
  if (res.ok) return res;
  const body = await res.json().catch(() => null) as { error?: string } | null;
  throw new ApiError(body?.error ?? "server");
}

/** Retries connection and server failures, and nothing else. */
export async function retrying<T>(work: () => Promise<T>, signal?: AbortSignal): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    try {
      return await work();
    } catch (e) {
      const temporary = e instanceof ApiError && (e.code === "offline" || e.code === "server");
      if (!temporary || attempt === 4 || signal?.aborted) throw e;
      await new Promise((r) => setTimeout(r, 1000 * 2 ** attempt));
    }
  }
}

const messages: Record<string, string> = {
  offline: "We can't reach the server. Check your connection and try again.",
  gone: "Gone. Just as intended.",
  full: "Storage is full right now. Try again later.",
  too_large: "That file is over the size limit.",
  slow_down: "Too many requests or wrong passwords from your network. Try again within the hour.",
  uploads_paused: "Uploads are paused right now. Try again later.",
};
export const explain = (e: unknown): string =>
  (e instanceof ApiError && messages[e.code]) || "Something went wrong on our side. Try again.";
