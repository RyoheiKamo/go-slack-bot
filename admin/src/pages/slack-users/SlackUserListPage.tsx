import { useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { fetchSlackUsers } from "../../api/slackUsers";
import SlackUserTable from "../../components/slack-users/SlackUserTable";
import type { SlackUser, SlackUserListMeta } from "../../types/slackUser";

export default function SlackUserListPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const appliedSlackUserId = searchParams.get("slack_user_id") ?? "";
  const appliedDisplayName = searchParams.get("display_name") ?? "";
  const [slackUserId, setSlackUserId] = useState(appliedSlackUserId);
  const [displayName, setDisplayName] = useState(appliedDisplayName);
  const [slackUsers, setSlackUsers] = useState<SlackUser[]>([]);
  const page = Number(searchParams.get("page") ?? "1");
  const [meta, setMeta] = useState<SlackUserListMeta | null>(null);
  // 取得が完了した検索条件。現在の条件と一致しなければ読み込み中とみなす
  const requestKey = JSON.stringify([page, appliedSlackUserId, appliedDisplayName]);
  const [loadedKey, setLoadedKey] = useState<string | null>(null);
  const loading = loadedKey !== requestKey;
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;

    fetchSlackUsers({
      page,
      slackUserId: appliedSlackUserId,
      displayName: appliedDisplayName,
    })
      .then((response) => {
        if (cancelled) return;
        setError(null);
        setSlackUsers(response.data);
        setMeta(response.meta);
      })
      .catch(() => {
        if (cancelled) return;
        setSlackUsers([]);
        setMeta(null);
        setError("Slackユーザー一覧の取得に失敗しました。");
      })
      .finally(() => {
        if (!cancelled) setLoadedKey(requestKey);
      });

    return () => {
      cancelled = true;
    };
  }, [requestKey, page, appliedSlackUserId, appliedDisplayName]);

  const handleSearch = () => {
    const params = new URLSearchParams();

    if (slackUserId) {
      params.set("slack_user_id", slackUserId);
    }

    if (displayName) {
      params.set("display_name", displayName);
    }

    params.set("page", "1");

    setSearchParams(params);
  };

  const handlePageChange = (newPage: number) => {
    const params = new URLSearchParams(searchParams);

    params.set("page", String(newPage));

    setSearchParams(params);
  };

  const handleClear = () => {
    setSlackUserId("");
    setDisplayName("");

    const params = new URLSearchParams();

    params.set("page", "1");

    setSearchParams(params);
  };

  return (
    <main>
      <h1>Slackユーザー一覧</h1>

      <div className="search-form">
        <label>
          Slack User ID
          <input
            value={slackUserId}
            onChange={(event) => setSlackUserId(event.target.value)}
          />
        </label>

        <label>
          Display Name
          <input
            value={displayName}
            onChange={(event) => setDisplayName(event.target.value)}
          />
        </label>

        <button type="button" onClick={handleSearch}>
          検索
        </button>

        <button type="button" onClick={handleClear}>
          クリア
        </button>
      </div>

      {loading ? (
        <p>読み込み中...</p>
      ) : error ? (
        <p>{error}</p>
      ) : slackUsers.length === 0 ? (
        <p>該当するSlackユーザーがありません。</p>
      ) : (
        <>
          <SlackUserTable slackUsers={slackUsers} />

          {meta && (
            <div className="pagination">
              <span>
                {meta.current_page} / {meta.last_page}
              </span>

              <div className="pagination-buttons">
                <button
                  type="button"
                  disabled={meta.current_page <= 1}
                  onClick={() => handlePageChange(meta.current_page - 1)}
                >
                  前へ
                </button>

                <button
                  type="button"
                  disabled={meta.current_page >= meta.last_page}
                  onClick={() => handlePageChange(meta.current_page + 1)}
                >
                  次へ
                </button>
              </div>
            </div>
          )}
        </>
      )}
    </main>
  );
}
