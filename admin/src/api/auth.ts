import type { AdminUser } from "../types/auth";
import { apiFetch } from "./client";

export class LoginError extends Error {}

async function ensureCsrfCookie(): Promise<void> {
  await apiFetch("/sanctum/csrf-cookie");
}

export async function login(email: string, password: string): Promise<AdminUser> {
  await ensureCsrfCookie();

  const response = await apiFetch("/api/admin/login", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ email, password }),
  });

  if (response.status === 422) {
    const body = await response.json().catch(() => null);
    const message =
      body?.errors?.email?.[0] ??
      body?.errors?.password?.[0] ??
      "メールアドレスまたはパスワードが正しくありません。";

    throw new LoginError(message);
  }

  if (response.status === 429) {
    throw new LoginError(
      "ログイン試行回数が多すぎます。しばらくしてから再度お試しください。",
    );
  }

  if (!response.ok) {
    throw new LoginError(`ログインに失敗しました。（${response.status}）`);
  }

  const body: { data: AdminUser } = await response.json();

  return body.data;
}

export async function logout(): Promise<void> {
  const response = await apiFetch("/api/admin/logout", {
    method: "POST",
  });

  // 419(CSRFトークン期限切れ)はセッションがすでに無効なので、ログアウト済みとして扱う
  if (!response.ok && response.status !== 419) {
    throw new Error(`Failed to logout: ${response.status}`);
  }
}

export async function fetchMe(): Promise<AdminUser> {
  const response = await apiFetch("/api/admin/me");

  if (!response.ok) {
    throw new Error(`Failed to fetch current user: ${response.status}`);
  }

  const body: { data: AdminUser } = await response.json();

  return body.data;
}
