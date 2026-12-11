// API client. The session token arrives in the URL fragment (#token=...),
// which browsers never send to the server. It is moved to sessionStorage and
// removed from the address bar, then sent only in the X-Forge-Token header.

import type { Envelope } from "./types";

const STORAGE_KEY = "forge.token";

export function takeToken(loc: Location = window.location, storage: Storage = window.sessionStorage): string | null {
  const m = /(?:^#|&)token=([0-9a-f]{64})(?:&|$)/.exec(loc.hash);
  if (m?.[1]) {
    storage.setItem(STORAGE_KEY, m[1]);
    window.history.replaceState(null, "", loc.pathname + loc.search);
    return m[1];
  }
  return storage.getItem(STORAGE_KEY);
}

export class ApiError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

let token: string | null = null;

export function setToken(t: string | null): void {
  token = t;
}

export function getDoc<T>(path: string, signal?: AbortSignal): Promise<T> {
  return request<T>("GET", path, undefined, signal);
}

// postDoc sends a JSON body to one of the few POST endpoints (actions,
// open, watch, cleanup scan).
export function postDoc<T>(path: string, body: unknown): Promise<T> {
  return request<T>("POST", path, body);
}

async function request<T>(method: "GET" | "POST", path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  if (!token) {
    throw new ApiError(401, "No session token. Open the link printed by 'forge dashboard'.");
  }
  let resp: Response;
  try {
    const headers: Record<string, string> = { "X-Forge-Token": token };
    if (method === "POST") headers["Content-Type"] = "application/json";
    resp = await fetch(`/api/v1/${path}`, {
      method,
      headers,
      body: method === "POST" ? JSON.stringify(body ?? {}) : undefined,
      signal,
      cache: "no-store",
    });
  } catch (e) {
    if (e instanceof DOMException && e.name === "AbortError") throw e;
    throw new ApiError(0, "Forge is not reachable. Is 'forge dashboard' still running?");
  }
  if (!resp.ok) {
    let msg = resp.statusText;
    try {
      msg = ((await resp.json()) as { error?: string }).error ?? msg;
    } catch {
      /* keep status text */
    }
    if (resp.status === 401) {
      msg = "This page's session has expired. Open the new link printed by 'forge dashboard'.";
    }
    throw new ApiError(resp.status, msg);
  }
  const env = (await resp.json()) as Envelope<T>;
  if (env.schema_version !== 1) {
    throw new ApiError(0, `Unsupported data version ${env.schema_version}; update the dashboard.`);
  }
  return env.data;
}
