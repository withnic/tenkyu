import { defineConfig } from "vitest/config";

export default defineConfig({
  build: { target: "es2022" },
  // Vitest は既定で CSS を空にするので、theme.test.ts が読む style.css だけ残す。
  test: { css: { include: [/\/src\/style\.css/] } },
});
