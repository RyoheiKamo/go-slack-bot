import { render, screen } from "@testing-library/react";
import { userEvent } from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { json } from "../../test/authFetchMock";
import FailedJobListPage from "./FailedJobListPage";

const failedJob = {
  id: 1,
  uuid: "9b2f6c1e-0000-4000-8000-000000000001",
  connection: "redis",
  queue: "default",
  job_name: "App\\Jobs\\ProcessSlackMessageJob",
  exception_summary: "RuntimeException: OpenAI APIへの接続に失敗しました。",
  failed_at: "2026-12-01T10:00:00+09:00",
};

const listResponse = (data = [failedJob]) =>
  json(200, {
    data,
    meta: { current_page: 1, last_page: 1, per_page: 20, total: data.length },
  });

describe("FailedJobListPage", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("displays failed jobs with link to detail", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(listResponse());

    render(
      <MemoryRouter>
        <FailedJobListPage />
      </MemoryRouter>,
    );

    const link = await screen.findByRole("link", {
      name: "ProcessSlackMessageJob",
    });
    expect(link).toHaveAttribute(
      "href",
      "/admin/failed-jobs/9b2f6c1e-0000-4000-8000-000000000001",
    );
    expect(
      screen.getByText("RuntimeException: OpenAI APIへの接続に失敗しました。"),
    ).toBeInTheDocument();
    expect(screen.getByText("default")).toBeInTheDocument();
  });

  it("shows empty message when there are no failed jobs", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(listResponse([]));

    render(
      <MemoryRouter>
        <FailedJobListPage />
      </MemoryRouter>,
    );

    expect(
      await screen.findByText("失敗したジョブはありません。"),
    ).toBeInTheDocument();
  });

  it("filters by queue", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(() =>
      Promise.resolve(listResponse()),
    );

    render(
      <MemoryRouter>
        <FailedJobListPage />
      </MemoryRouter>,
    );

    await screen.findByRole("link", { name: "ProcessSlackMessageJob" });

    const user = userEvent.setup();
    await user.type(screen.getByLabelText("Queue"), "persist");
    await user.click(screen.getByRole("button", { name: "検索" }));

    expect(globalThis.fetch).toHaveBeenLastCalledWith(
      expect.stringContaining("queue=persist"),
      expect.any(Object),
    );
  });

  it("does not get stuck loading when searching with unchanged conditions", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(() =>
      Promise.resolve(listResponse()),
    );

    render(
      <MemoryRouter>
        <FailedJobListPage />
      </MemoryRouter>,
    );

    await screen.findByRole("link", { name: "ProcessSlackMessageJob" });

    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "検索" }));
    await user.click(screen.getByRole("button", { name: "クリア" }));

    expect(screen.queryByText("読み込み中...")).not.toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "ProcessSlackMessageJob" }),
    ).toBeInTheDocument();
  });

  it("shows error message when fetch fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(json(500));

    render(
      <MemoryRouter>
        <FailedJobListPage />
      </MemoryRouter>,
    );

    expect(
      await screen.findByText("失敗ジョブ一覧の取得に失敗しました。"),
    ).toBeInTheDocument();
  });

  it("shows notice passed from detail page", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(listResponse([]));

    render(
      <MemoryRouter
        initialEntries={[
          {
            pathname: "/admin/failed-jobs",
            state: { notice: "失敗ジョブを削除しました。" },
          },
        ]}
      >
        <FailedJobListPage />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("status")).toHaveTextContent(
      "失敗ジョブを削除しました。",
    );
  });
});
