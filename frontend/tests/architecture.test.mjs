import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  countCoreTargets,
  runDependencyCheck,
} from "../scripts/dependency-cruiser-check.mjs";

const roots = [];

afterEach(() => {
  while (roots.length > 0) {
    rmSync(roots.pop(), { recursive: true, force: true });
  }
});

function fixture(files) {
  const root = mkdtempSync(join(tmpdir(), "tenkyu-depcruise-"));
  roots.push(root);
  writeFileSync(
    join(root, "tsconfig.json"),
    JSON.stringify({
      compilerOptions: {
        target: "ES2022",
        module: "ESNext",
        moduleResolution: "Bundler",
        strict: true,
        noEmit: true,
      },
      include: ["src"],
    }),
  );
  for (const [name, content] of Object.entries(files)) {
    const path = join(root, name);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, content);
  }
  return root;
}

describe("dependency rules", () => {
  it("counts Core targets", () => {
    expect(
      countCoreTargets({
        modules: [
          { source: "src/features/demo/service.ts" },
          { source: "src/features/demo/schema.ts" },
          { source: "src/features/demo/components/view.ts" },
        ],
      }),
    ).toBe(2);
    expect(countCoreTargets({ modules: [] })).toBe(0);
  });

  it("accepts allowed imports", () => {
    const root = fixture({
      "src/features/demo/service.ts": "export const value = 1;\n",
      "src/features/demo/schema.ts":
        'import { value } from "./service";\nexport const parsed = value;\n',
      "src/features/demo/components/view.ts":
        'import { parsed } from "../schema";\nexport const view = parsed;\n',
    });
    const outcome = runDependencyCheck(root);
    expect(outcome.ok).toBe(true);
  });

  it("rejects Core OS API imports", () => {
    const root = fixture({
      "src/features/demo/service.ts":
        'import { readFileSync } from "node:fs";\nexport const read = readFileSync;\n',
      "src/features/demo/components/view.ts": "export const view = 1;\n",
    });
    const outcome = runDependencyCheck(root);
    expect(outcome.ok).toBe(false);
    expect(outcome.message).toMatch(/core-no-node/);
  });

  it("rejects zero Core targets", () => {
    const root = fixture({
      "src/features/demo/components/view.ts": "export const view = 1;\n",
    });
    const outcome = runDependencyCheck(root);
    expect(outcome.ok).toBe(false);
    expect(outcome.message).toMatch(/no Core targets/);
  });
});
