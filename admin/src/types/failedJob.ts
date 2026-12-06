export type FailedJob = {
  id: number;
  uuid: string;
  connection: string;
  queue: string;
  job_name: string;
  exception_summary: string;
  failed_at: string;
};

export type FailedJobDetail = FailedJob & {
  attempts: number | null;
  max_tries: number | null;
  exception: string;
  payload: string;
};

export type FailedJobListMeta = {
  current_page: number;
  last_page: number;
  per_page: number;
  total: number;
};

export type FailedJobListResponse = {
  data: FailedJob[];
  meta: FailedJobListMeta;
};
