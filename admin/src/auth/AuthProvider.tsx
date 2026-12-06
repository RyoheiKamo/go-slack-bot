import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import * as authApi from "../api/auth";
import { setUnauthorizedHandler } from "../api/client";
import { AuthContext, type AuthState } from "./AuthContext";

export function AuthProvider({ children }: { children: ReactNode }) {
  const [state, setState] = useState<AuthState>({ status: "loading" });

  useEffect(() => {
    // どのAPIでも401が返ったらセッション切れとみなしてログイン画面へ戻す
    setUnauthorizedHandler(() => setState({ status: "guest" }));

    let cancelled = false;

    authApi
      .fetchMe()
      .then((user) => {
        if (!cancelled) {
          setState({ status: "authenticated", user });
        }
      })
      .catch(() => {
        if (!cancelled) {
          setState({ status: "guest" });
        }
      });

    return () => {
      cancelled = true;
      setUnauthorizedHandler(null);
    };
  }, []);

  const login = useCallback(async (email: string, password: string) => {
    const user = await authApi.login(email, password);
    setState({ status: "authenticated", user });
  }, []);

  const logout = useCallback(async () => {
    try {
      await authApi.logout();
    } finally {
      setState({ status: "guest" });
    }
  }, []);

  const value = useMemo(
    () => ({ state, login, logout }),
    [state, login, logout],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}
