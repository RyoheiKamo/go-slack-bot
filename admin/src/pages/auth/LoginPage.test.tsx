import { render, screen } from "@testing-library/react";
import { userEvent } from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AuthProvider } from "../../auth/AuthProvider";
import { RequireAuth } from "../../auth/RequireAuth";
import { json, mockFetchRoutes } from "../../test/authFetchMock";
import LoginPage from "./LoginPage";

const adminUser = { id: 1, name: "Admin", email: "admin@example.com" };

const renderApp = (initialPath: string) =>
  render(
    <MemoryRouter initialEntries={[initialPath]}>
      <AuthProvider>
        <Routes>
          <Route path="/admin/login" element={<LoginPage />} />
          <Route element={<RequireAuth />}>
            <Route
              path="/admin/conversations"
              element={<p>会話一覧ページ</p>}
            />
            <Route path="/admin/slack-users" element={<p>ユーザー一覧ページ</p>} />
          </Route>
        </Routes>
      </AuthProvider>
    </MemoryRouter>,
  );

const fillAndSubmit = async (password = "secret-password") => {
  const user = userEvent.setup();
  await user.type(
    await screen.findByLabelText("メールアドレス"),
    "admin@example.com",
  );
  await user.type(screen.getByLabelText("パスワード"), password);
  await user.click(screen.getByRole("button", { name: "ログイン" }));
};

describe("LoginPage / RequireAuth", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("redirects guests to login and returns to the original page after login", async () => {
    let loggedIn = false;
    const fetchMock = mockFetchRoutes({
      "/api/admin/me": () =>
        loggedIn ? json(200, { data: adminUser }) : json(401),
      "/sanctum/csrf-cookie": () => new Response(null, { status: 204 }),
      "/api/admin/login": () => {
        loggedIn = true;
        return json(200, { data: adminUser });
      },
    });

    renderApp("/admin/slack-users");

    expect(
      await screen.findByRole("heading", { name: "管理画面ログイン" }),
    ).toBeInTheDocument();

    await fillAndSubmit();

    expect(await screen.findByText("ユーザー一覧ページ")).toBeInTheDocument();
    expect(screen.getByText("Admin")).toBeInTheDocument();

    const loginCall = fetchMock.mock.calls.find(
      ([url]) => url === "/api/admin/login",
    );
    expect(loginCall?.[1]?.method).toBe("POST");
    expect(JSON.parse(String(loginCall?.[1]?.body))).toEqual({
      email: "admin@example.com",
      password: "secret-password",
    });
  });

  it("shows validation message when credentials are wrong", async () => {
    mockFetchRoutes({
      "/api/admin/me": () => json(401),
      "/sanctum/csrf-cookie": () => new Response(null, { status: 204 }),
      "/api/admin/login": () =>
        json(422, {
          message: "invalid",
          errors: {
            email: ["メールアドレスまたはパスワードが正しくありません。"],
          },
        }),
    });

    renderApp("/admin/login");

    await fillAndSubmit("wrong-password");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "メールアドレスまたはパスワードが正しくありません。",
    );
  });

  it("shows rate limit message on 429", async () => {
    mockFetchRoutes({
      "/api/admin/me": () => json(401),
      "/sanctum/csrf-cookie": () => new Response(null, { status: 204 }),
      "/api/admin/login": () => json(429),
    });

    renderApp("/admin/login");

    await fillAndSubmit();

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "ログイン試行回数が多すぎます",
    );
  });

  it("renders protected page when already authenticated", async () => {
    mockFetchRoutes({
      "/api/admin/me": () => json(200, { data: adminUser }),
    });

    renderApp("/admin/conversations");

    expect(await screen.findByText("会話一覧ページ")).toBeInTheDocument();
  });

  it("returns to login after logout", async () => {
    mockFetchRoutes({
      "/api/admin/me": () => json(200, { data: adminUser }),
      "/api/admin/logout": () => new Response(null, { status: 204 }),
    });

    renderApp("/admin/conversations");

    await userEvent.click(
      await screen.findByRole("button", { name: "ログアウト" }),
    );

    expect(
      await screen.findByRole("heading", { name: "管理画面ログイン" }),
    ).toBeInTheDocument();
  });
});
