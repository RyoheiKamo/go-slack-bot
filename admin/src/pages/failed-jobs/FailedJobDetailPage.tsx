import { useEffect, useState } from "react";
import { useLocation, useNavigate, useParams } from "react-router-dom";
import {
  deleteFailedJob,
  fetchFailedJobDetail,
  retryFailedJob,
} from "../../api/failedJobs";
import type { FailedJobDetail } from "../../types/failedJob";
import { formatDateTime } from "../../utils/date";

type LoadState =
  | { status: "loading" }
  | { status: "loaded"; failedJob: FailedJobDetail }
  | { status: "not-found" }
  | { status: "error" };

const LIST_PATH = "/admin/failed-jobs";

export default function FailedJobDetailPage() {
  const { uuid = "" } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const from = (location.state as { from?: string } | null)?.from ?? LIST_PATH;
  const [loadState, setLoadState] = useState<LoadState>({ status: "loading" });
  const [processing, setProcessing] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;

    fetchFailedJobDetail(uuid)
      .then((response) => {
        if (!cancelled) {
          setLoadState({ status: "loaded", failedJob: response.data });
        }
      })
      .catch((error: unknown) => {
        if (cancelled) return;
        setLoadState(
          error instanceof Error && error.message === "NOT_FOUND"
            ? { status: "not-found" }
            : { status: "error" },
        );
      });

    return () => {
      cancelled = true;
    };
  }, [uuid]);

  const backToList = (notice?: string) => {
    navigate(notice ? LIST_PATH : from, notice ? { state: { notice } } : undefined);
  };

  const runAction = async (
    action: (uuid: string) => Promise<void>,
    confirmMessage: string,
    successNotice: string,
    failureMessage: string,
  ) => {
    if (!window.confirm(confirmMessage)) {
      return;
    }

    setProcessing(true);
    setActionError(null);

    try {
      await action(uuid);
      backToList(successNotice);
    } catch (error) {
      setActionError(
        error instanceof Error && error.message === "NOT_FOUND"
          ? "このジョブはすでに再実行または削除されています。"
          : failureMessage,
      );
      setProcessing(false);
    }
  };

  const handleRetry = () =>
    runAction(
      retryFailedJob,
      "このジョブを再実行しますか？\n元のキューへ戻され、失敗ジョブ一覧からは削除されます。",
      "ジョブを再実行キューへ投入しました。",
      "再実行に失敗しました。",
    );

  const handleDelete = () =>
    runAction(
      deleteFailedJob,
      "このジョブを削除しますか？\n削除すると再実行できなくなります。",
      "失敗ジョブを削除しました。",
      "削除に失敗しました。",
    );

  if (loadState.status === "loading") {
    return (
      <main>
        <p>読み込み中...</p>
      </main>
    );
  }

  if (loadState.status !== "loaded") {
    return (
      <main>
        <h1>
          {loadState.status === "not-found"
            ? "失敗ジョブが見つかりません"
            : "エラー"}
        </h1>

        <p>
          {loadState.status === "not-found"
            ? "指定された失敗ジョブは存在しないか、すでに再実行または削除されています。"
            : "失敗ジョブ詳細の取得に失敗しました。"}
        </p>

        <button type="button" onClick={() => backToList()}>
          一覧へ戻る
        </button>
      </main>
    );
  }

  const { failedJob } = loadState;

  return (
    <main>
      <button type="button" onClick={() => backToList()}>
        一覧へ戻る
      </button>

      <h1>失敗ジョブ詳細</h1>

      <div className="action-buttons">
        <button type="button" onClick={handleRetry} disabled={processing}>
          再実行
        </button>
        <button
          type="button"
          className="danger"
          onClick={handleDelete}
          disabled={processing}
        >
          削除
        </button>
      </div>

      {actionError && <p role="alert">{actionError}</p>}

      <dl>
        <dt>UUID</dt>
        <dd>{failedJob.uuid}</dd>

        <dt>Job</dt>
        <dd>{failedJob.job_name}</dd>

        <dt>Connection / Queue</dt>
        <dd>
          {failedJob.connection} / {failedJob.queue}
        </dd>

        <dt>Attempts</dt>
        <dd>
          {failedJob.attempts ?? "-"} / {failedJob.max_tries ?? "-"}
        </dd>

        <dt>Failed At</dt>
        <dd>{formatDateTime(failedJob.failed_at)}</dd>
      </dl>

      <h2>Exception</h2>
      <pre className="code-block">{failedJob.exception}</pre>

      <h2>Payload</h2>
      <pre className="code-block">{failedJob.payload}</pre>
    </main>
  );
}
