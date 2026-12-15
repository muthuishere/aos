import { defineConfig } from "@playwright/test";

export default defineConfig({
  testMatch: "*.spec.js",
  timeout: 60_000,
  expect: { timeout: 10_000 },
  workers: 2, // one browser and one aos server per spec file
  retries: 0, // a test that needs a second try has found something
  forbidOnly: !!process.env.CI,
  reporter: "list",
  globalSetup: "./build.js",
  outputDir: "test-results",
});
