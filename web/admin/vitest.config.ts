import { defineConfig } from "vitest/config";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  plugins: [vue()],
  test: {
    environment: "happy-dom",
    include: ["tests/components/**/*.test.ts"],
    testTimeout: 15000,
    restoreMocks: true,
    coverage: {
      provider: "v8",
      include: ["src/**/*.{ts,vue}"],
      exclude: ["src/main.ts"],
      reporter: ["text-summary"],
      reportsDirectory: "coverage",
      thresholds: {
        lines: 26,
        functions: 22,
        branches: 24,
        statements: 25,
      },
    },
  },
});
