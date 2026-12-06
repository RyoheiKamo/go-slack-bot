import { Navigate, NavLink, Outlet, useLocation } from "react-router-dom";
import { useAuth } from "./useAuth";

/**
 * ログイン済みの場合のみ子ルートを表示する。
 * 未ログインならログイン画面へ遷移し、ログイン後に元の画面へ戻れるよう遷移元を渡す。
 */
export function RequireAuth() {
  const { state, logout } = useAuth();
  const location = useLocation();

  if (state.status === "loading") {
    return (
      <main>
        <p>読み込み中...</p>
      </main>
    );
  }

  if (state.status === "guest") {
    return <Navigate to="/admin/login" replace state={{ from: location }} />;
  }

  return (
    <>
      <header className="admin-header">
        <strong>AI Slack Bot 管理画面</strong>
        <nav className="admin-nav">
          <NavLink to="/admin/conversations">会話履歴</NavLink>
          <NavLink to="/admin/slack-users">Slackユーザー</NavLink>
          <NavLink to="/admin/slack-channels">Slackチャンネル</NavLink>
          <NavLink to="/admin/failed-jobs">失敗ジョブ</NavLink>
        </nav>
        <div className="admin-header-user">
          <span>{state.user.name}</span>
          <button type="button" onClick={() => void logout()}>
            ログアウト
          </button>
        </div>
      </header>
      <Outlet />
    </>
  );
}
