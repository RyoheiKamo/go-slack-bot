import { render, screen } from "@testing-library/react";
import { userEvent } from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { json, mockFetchRoutes } from "../../test/authFetchMock";
import FailedJobDetailPage from "./FailedJobDetailPage";
import FailedJobListPage from "./FailedJobListPage";

const uuid = "9b2f6c1e-0000-4000-8000-000000000001";
const detailPath = `/api/admin/failed-jobs/${uuid}`;

const detail = {
  id: 1,
  uuid,
  connection: "redis",
  queue: "default",
  job_name: "ProcessSlackMessageJob",
  exception_summary: "process message: 接続失敗",
  failed_at: "2026-12-01T10:00:00+09:00",
  attempts: 3,
  max_tries: 3,
  exception: "process message: 接続失敗\ndial tcp 127.0.0.1:6379: connect: connection refused",
  payload: '{\n    "displayName": "ProcessSlackMessageJob",\n    "job": "slack:process_message"\n}',
};

const emptyList = () =>
  json(200, {
    data: [],
    meta: { current_page: 1, last_page: 1, per_page: 20, total: 0 },
  });

const renderPage = () =>
  render(
    <MemoryRouter initialEntries={[`/admin/failed-jobs/${uuid}`]}>
      <Routes>
        <Route path="/admin/failed-jobs" element={<FailedJobListPage />} />
        <Route
          path="/admin/failed-jobs/:uuid"
          element={<FailedJobDetailPage />}
        />
      </Routes>
    </MemoryRouter>,
  );

describe("FailedJobDetailPage", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("displays failed job detail", async () => {
    mockFetchRoutes({ [detailPath]: () => json(200, { data: detail }) });

    renderPage();

    expect(
      await screen.findByText("ProcessSlackMessageJob"),
    ).toBeInTheDocument();
    expect(screen.getByText("3 / 3")).toBeInTheDocument();
    expect(screen.getByText(/connection refused/)).toBeInTheDocument();
    expect(screen.getByText(/"displayName"/)).toBeInTheDocument();
  });

  it("retries the job after confirmation and returns to list", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    const fetchMock = mockFetchRoutes({
      [detailPath]: () => json(200, { data: detail }),
      [`${detailPath}/retry`]: () => json(202, { message: "ok" }),
      "/api/admin/failed-jobs": emptyList,
    });

    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "再実行" }));

    expect(await screen.findByRole("status")).toHaveTextContent(
      "ジョブを再実行キューへ投入しました。",
    );
    const retryCall = fetchMock.mock.calls.find(
      ([url]) => url === `${detailPath}/retry`,
    );
    expect(retryCall?.[1]?.method).toBe("POST");
  });

  it("does nothing when deletion is cancelled", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(false);
    const fetchMock = mockFetchRoutes({
      [detailPath]: () => json(200, { data: detail }),
    });

    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "削除" }));

    expect(
      fetchMock.mock.calls.some(([, init]) => init?.method === "DELETE"),
    ).toBe(false);
    expect(
      screen.getByRole("heading", { name: "失敗ジョブ詳細" }),
    ).toBeInTheDocument();
  });

  it("deletes the job after confirmation and returns to list", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    mockFetchRoutes({
      [detailPath]: (init) =>
        init?.method === "DELETE"
          ? new Response(null, { status: 204 })
          : json(200, { data: detail }),
      "/api/admin/failed-jobs": emptyList,
    });

    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "削除" }));

    expect(await screen.findByRole("status")).toHaveTextContent(
      "失敗ジョブを削除しました。",
    );
  });

  it("shows message when job was already removed", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    mockFetchRoutes({
      [detailPath]: () => json(200, { data: detail }),
      [`${detailPath}/retry`]: () => json(404),
    });

    renderPage();

    await userEvent.click(await screen.findByRole("button", { name: "再実行" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "このジョブはすでに再実行または削除されています。",
    );
  });

  it("shows not found page", async () => {
    mockFetchRoutes({ [detailPath]: () => json(404) });

    renderPage();

    expect(
      await screen.findByRole("heading", { name: "失敗ジョブが見つかりません" }),
    ).toBeInTheDocument();
  });
});
