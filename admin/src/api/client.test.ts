import { afterEach, describe, expect, it, vi } from "vitest";
import { apiFetch, setUnauthorizedHandler, UnauthorizedError } from "./client";

const jsonResponse = (status: number) =>
  new Response(JSON.stringify({}), {
    status,
    headers: { "Content-Type": "application/json" },
  });

const lastHeaders = (): Headers =>
  new Headers(vi.mocked(globalThis.fetch).mock.lastCall?.[1]?.headers);

describe("apiFetch", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    setUnauthorizedHandler(null);
    document.cookie = "XSRF-TOKEN=; expires=Thu, 01 Jan 1970 00:00:00 GMT";
  });

  it("sends Accept header and same-origin credentials", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse(200));

    await apiFetch("/api/admin/me");

    expect(lastHeaders().get("Accept")).toBe("application/json");
    expect(vi.mocked(globalThis.fetch).mock.lastCall?.[1]?.credentials).toBe(
      "same-origin",
    );
  });

  it("attaches X-XSRF-TOKEN to non-GET requests", async () => {
    document.cookie = `XSRF-TOKEN=${encodeURIComponent("token=value")}`;
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse(200));

    await apiFetch("/api/admin/logout", { method: "POST" });

    expect(lastHeaders().get("X-XSRF-TOKEN")).toBe("token=value");
  });

  it("does not attach X-XSRF-TOKEN to GET requests", async () => {
    document.cookie = "XSRF-TOKEN=token";
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse(200));

    await apiFetch("/api/admin/me");

    expect(lastHeaders().has("X-XSRF-TOKEN")).toBe(false);
  });

  it("notifies handler and throws on 401", async () => {
    const handler = vi.fn();
    setUnauthorizedHandler(handler);
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse(401));

    await expect(apiFetch("/api/admin/conversations")).rejects.toBeInstanceOf(
      UnauthorizedError,
    );
    expect(handler).toHaveBeenCalledTimes(1);
  });
});
