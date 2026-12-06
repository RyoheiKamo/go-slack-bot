import { vi } from "vitest";

type Handler = (init?: RequestInit) => Response | Promise<Response>;

export const json = (status: number, body: unknown = {}): Response =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });

/**
 * URLのパス部分ごとにレスポンスを返すfetchモックを設定する。
 * 未定義のパスは404を返す。
 */
export function mockFetchRoutes(routes: Record<string, Handler>) {
  return vi.spyOn(globalThis, "fetch").mockImplementation((input, init) => {
    const url = typeof input === "string" ? input : input.toString();
    const path = url.split("?")[0];
    const handler = routes[path];

    return Promise.resolve(handler ? handler(init) : json(404));
  });
}
