import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import { AuthProvider } from "./auth/AuthProvider";
import { RequireAuth } from "./auth/RequireAuth";
import LoginPage from "./pages/auth/LoginPage";
import { ConversationDetailPage } from "./pages/conversations/ConversationDetailPage";
import { ConversationListPage } from "./pages/conversations/ConversationListPage";
import FailedJobDetailPage from "./pages/failed-jobs/FailedJobDetailPage";
import FailedJobListPage from "./pages/failed-jobs/FailedJobListPage";
import SlackChannelListPage from "./pages/slack-channels/SlackChannelListPage";
import SlackUserListPage from "./pages/slack-users/SlackUserListPage";

function App() {
  return (
    <BrowserRouter>
      <AuthProvider>
        <Routes>
          <Route path="/admin/login" element={<LoginPage />} />

          <Route element={<RequireAuth />}>
            <Route
              path="/admin"
              element={<Navigate to="/admin/conversations" replace />}
            />
            <Route
              path="/admin/conversations"
              element={<ConversationListPage />}
            />
            <Route
              path="/admin/conversations/:id"
              element={<ConversationDetailPage />}
            />
            <Route
              path="/admin/slack-channels"
              element={<SlackChannelListPage />}
            />
            <Route path="/admin/slack-users" element={<SlackUserListPage />} />
            <Route path="/admin/failed-jobs" element={<FailedJobListPage />} />
            <Route
              path="/admin/failed-jobs/:uuid"
              element={<FailedJobDetailPage />}
            />
          </Route>
        </Routes>
      </AuthProvider>
    </BrowserRouter>
  );
}

export default App;
