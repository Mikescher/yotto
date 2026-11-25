export class HttpError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly body: unknown,
  ) {
    super(message);
    this.name = "HttpError";
  }
}

export function csrfToken(): string {
  return document.querySelector<HTMLMetaElement>('meta[name="csrf-token"]')?.content ?? "";
}

export interface RequestOptions {
  method?: string;
  json?: unknown;
  body?: BodyInit;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}

const SAFE_METHODS = new Set(["GET", "HEAD", "OPTIONS"]);

/** fetch with session cookie and CSRF header; throws HttpError on non-2xx responses. */
export async function request(url: string, opts: RequestOptions = {}): Promise<Response> {
  const method = (opts.method ?? (opts.json !== undefined || opts.body !== undefined ? "POST" : "GET")).toUpperCase();
  const headers: Record<string, string> = { Accept: "application/json, text/html;q=0.9", ...opts.headers };
  let body = opts.body;
  if (opts.json !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(opts.json);
  }
  if (!SAFE_METHODS.has(method)) headers["X-CSRF-Token"] = csrfToken();

  const resp = await fetch(url, { method, headers, body, signal: opts.signal, credentials: "same-origin" });
  if (resp.ok) return resp;

  if (resp.status === 401) {
    window.location.href = "/login?next=" + encodeURIComponent(window.location.pathname + window.location.search);
  }

  let payload: unknown = null;
  let message = `${resp.status} ${resp.statusText}`;
  const text = await resp.text().catch(() => "");
  try {
    payload = JSON.parse(text);
    const { message: msg, errorcode } = payload as { message?: unknown; errorcode?: unknown };
    if (typeof msg === "string" && msg) message = msg;
    else if (typeof errorcode === "string" && errorcode) message = `${resp.status} ${errorcode}`;
  } catch {
    payload = text;
    if (text && text.length < 200 && !text.trimStart().startsWith("<")) message = text;
  }
  throw new HttpError(resp.status, message, payload);
}

export async function getJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  return (await request(url, { signal })).json() as Promise<T>;
}

export async function sendJSON<T>(method: "POST" | "PUT" | "PATCH" | "DELETE", url: string, json?: unknown): Promise<T> {
  const resp = await request(url, { method, json });
  if (resp.status === 204) return undefined as T;
  return resp.json() as Promise<T>;
}

export async function getHTML(url: string, signal?: AbortSignal): Promise<string> {
  return (await request(url, { signal, headers: { Accept: "text/html" } })).text();
}
