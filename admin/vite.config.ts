import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [react()],

  // 本番では Go サーバーが /admin/ で配信する（internal/admin/static.go）
  base: "/admin/",

  server: {
    proxy: {
      "/api": {
        target: "http://localhost:8081",
        changeOrigin: true,
      },
      // CSRF Cookie の発行（GET /sanctum/csrf-cookie）
      "/sanctum": {
        target: "http://localhost:8081",
        changeOrigin: true,
      },
    },
  },

  test: {
    environment: "jsdom",
    setupFiles: "./src/test/setup.ts",
  },
});
