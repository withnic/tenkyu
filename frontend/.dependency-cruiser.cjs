/** @type {import('dependency-cruiser').IConfiguration} */
module.exports = {
  forbidden: [
    {
      name: "core-no-node-builtins",
      severity: "error",
      comment: "Core must not use Node.js built-in modules.",
      from: { path: "^src/features/[^/]+/(service|schema)\\.ts$" },
      to: { dependencyTypes: ["core"] },
    },
    {
      name: "core-no-node-prefix",
      severity: "error",
      comment: "Core must not use node: imports.",
      from: { path: "^src/features/[^/]+/(service|schema)\\.ts$" },
      to: { path: "^node:" },
    },
    {
      name: "core-no-ui-db",
      severity: "error",
      comment: "Core must not import UI frameworks, IPC runtimes or DB clients.",
      from: { path: "^src/features/[^/]+/(service|schema)\\.ts$" },
      to: {
        path: "(^|/)(electron|@wailsio|react|react-dom|vue|svelte|better-sqlite3|sqlite3|mysql2|pg|knex|typeorm|prisma|drizzle-orm)(/|$)",
      },
    },
    {
      name: "core-no-infra",
      severity: "error",
      comment: "Core must not import feature repositories.",
      from: { path: "^src/features/[^/]+/(service|schema)\\.ts$" },
      to: { path: "(^|/)repository\\.(ts|js)$" },
    },
    {
      name: "components-no-repository",
      severity: "error",
      comment: "Components must go through Core instead of repositories.",
      from: { path: "^src/features/[^/]+/components/" },
      to: { path: "(^|/)repository\\.(ts|js)$" },
    },
    {
      name: "components-no-node-builtins",
      severity: "error",
      comment: "Renderer components must not use Node.js built-in modules.",
      from: { path: "^src/features/[^/]+/components/" },
      to: { dependencyTypes: ["core"] },
    },
    {
      name: "components-no-node-prefix",
      severity: "error",
      comment: "Renderer components must not use node: imports.",
      from: { path: "^src/features/[^/]+/components/" },
      to: { path: "^node:" },
    },
    {
      name: "components-no-electron",
      severity: "error",
      comment: "Renderer components must not use Electron or the Wails runtime directly.",
      from: { path: "^src/features/[^/]+/components/" },
      to: { path: "(^|/)(electron|@wailsio)(/|$)" },
    },
  ],
  options: {
    doNotFollow: { path: "node_modules" },
    tsConfig: { fileName: "tsconfig.json" },
    enhancedResolveOptions: { extensions: [".ts", ".js", ".mjs", ".json"] },
  },
};
