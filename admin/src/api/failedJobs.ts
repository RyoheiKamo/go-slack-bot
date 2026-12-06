import type {
  FailedJobDetail,
  FailedJobListResponse,
} from "../types/failedJob";
import { apiFetch } from "./client";

type FetchFailedJobsParams = {
  page?: number;
  queue?: string;
};

export async function fetchFailedJobs(
  params: FetchFailedJobsParams = {},
): Promise<FailedJobListResponse> {
  const searchParams = new URLSearchParams();

  if (params.page) {
    searchParams.set("page", String(params.page));
  }

  if (params.queue) {
    searchParams.set("queue", params.queue);
  }

  const query = searchParams.toString();

  const response = await apiFetch(
    `/api/admin/failed-jobs${query ? `?${query}` : ""}`,
  );

  if (!response.ok) {
    throw new Error(`Failed to fetch failed jobs: ${response.status}`);
  }

  return response.json();
}

export async function fetchFailedJobDetail(
  uuid: string,
): Promise<{ data: FailedJobDetail }> {
  const response = await apiFetch(
    `/api/admin/failed-jobs/${encodeURIComponent(uuid)}`,
  );

  if (response.status === 404) {
    throw new Error("NOT_FOUND");
  }

  if (!response.ok) {
    throw new Error(`Failed to fetch failed job detail: ${response.status}`);
  }

  return response.json();
}

export async function retryFailedJob(uuid: string): Promise<void> {
  const response = await apiFetch(
    `/api/admin/failed-jobs/${encodeURIComponent(uuid)}/retry`,
    { method: "POST" },
  );

  if (response.status === 404) {
    throw new Error("NOT_FOUND");
  }

  if (!response.ok) {
    throw new Error(`Failed to retry failed job: ${response.status}`);
  }
}

export async function deleteFailedJob(uuid: string): Promise<void> {
  const response = await apiFetch(
    `/api/admin/failed-jobs/${encodeURIComponent(uuid)}`,
    { method: "DELETE" },
  );

  if (response.status === 404) {
    throw new Error("NOT_FOUND");
  }

  if (!response.ok) {
    throw new Error(`Failed to delete failed job: ${response.status}`);
  }
}
