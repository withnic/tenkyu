import { spawnSync } from "node:child_process";
import { fileURLToPath, pathToFileURL } from "node:url";

const frontendRoot = fileURLToPath(new URL("../", import.meta.url));
const cruiseBin = fileURLToPath(
  new URL("../node_modules/dependency-cruiser/bin/dependency-cruiser.mjs", import.meta.url),
);
const configPath = fileURLToPath(new URL("../.dependency-cruiser.cjs", import.meta.url));
const coreTarget = /^src\/features\/[^/]+\/(service|schema)\.ts$/;
const maxBufferBytes = 16 * 1024 * 1024;

export function countCoreTargets(result) {
  const modules = Array.isArray(result.modules) ? result.modules : [];
  return modules.filter((module) => coreTarget.test(module.source)).length;
}

export function runDependencyCheck(targetRoot = frontendRoot) {
  const cruise = spawnSync(
    process.execPath,
    [cruiseBin, "src", "--config", configPath, "--output-type", "json"],
    { cwd: targetRoot, encoding: "utf8", maxBuffer: maxBufferBytes },
  );
  if (cruise.error) {
    return { ok: false, message: `depcruise failed: ${cruise.error.message}` };
  }
  if (!cruise.stdout) {
    return { ok: false, message: `depcruise failed: ${cruise.stderr || `exit ${cruise.status}`}` };
  }
  let result;
  try {
    result = JSON.parse(cruise.stdout);
  } catch {
    return { ok: false, message: `depcruise output is not JSON: ${cruise.stderr}` };
  }
  if (countCoreTargets(result) === 0) {
    return {
      ok: false,
      message: "no Core targets found under src/features/*/service.ts or schema.ts",
    };
  }
  const violations = result.summary?.violations ?? [];
  if (violations.length > 0) {
    const lines = violations.map(
      (violation) =>
        `${violation.from} -> ${violation.to} (${violation.rule?.name ?? "unknown rule"})`,
    );
    return { ok: false, message: `dependency violations:\n${lines.join("\n")}` };
  }
  return { ok: true, message: "dependency rules satisfied" };
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  const outcome = runDependencyCheck(process.argv[2] ?? frontendRoot);
  console.log(outcome.message);
  process.exitCode = outcome.ok ? 0 : 1;
}
