import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "e2e",
  use: {
    baseURL: `http://127.0.0.1:${process.env.TRUST_WEB_PORT ?? "8080"}`,
    browserName: "chromium",
  },
});
