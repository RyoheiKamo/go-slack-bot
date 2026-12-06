/**
 * 管理APIへのリクエストを共通化するfetchラッパー。
 *
 * - 管理API(Go)のCookieセッション認証を前提とする(GET /sanctum/csrf-cookieでCookieを受け取ってからログインする)
 * - 状態を変更するリクエストにはXSRF-TOKEN CookieをX-XSRF-TOKENヘッダーとして付与する
 * - 401を受け取ったら登録済みのハンドラーへ通知し、UnauthorizedErrorを投げる
 */

const SAFE_METHODS = ["GET", "HEAD", "OPTIONS"];

export class UnauthorizedError extends Error {
  constructor() {
    super("UNAUTHORIZED");
    this.name = "UnauthorizedError";
  }
}

let unauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

function readCookie(name: string): string | null {
  const prefix = `${name}=`;

  for (const cookie of document.cookie.split(";")) {
    const trimmed = cookie.trim();

    if (trimmed.startsWith(prefix)) {
      return decodeURIComponent(trimmed.slice(prefix.length));
    }
  }

  return null;
}

export async function apiFetch(
  input: string,
  init: RequestInit = {},
): Promise<Response> {
  const method = (init.method ?? "GET").toUpperCase();
  const headers = new Headers(init.headers);

  if (!headers.has("Accept")) {
    headers.set("Accept", "application/json");
  }

  headers.set("X-Requested-With", "XMLHttpRequest");

  if (!SAFE_METHODS.includes(method)) {
    const xsrfToken = readCookie("XSRF-TOKEN");

    if (xsrfToken) {
      headers.set("X-XSRF-TOKEN", xsrfToken);
    }
  }

  const response = await fetch(input, {
    ...init,
    headers,
    credentials: "same-origin",
  });

  if (response.status === 401) {
    unauthorizedHandler?.();
    throw new UnauthorizedError();
  }

  return response;
}
