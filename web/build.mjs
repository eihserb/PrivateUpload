import { build } from "esbuild";
import { cp, mkdir, rm } from "node:fs/promises";

await rm("dist", { recursive: true, force: true });
await mkdir("dist/assets", { recursive: true });
await Promise.all([
  build({
    entryPoints: ["src/upload.ts", "src/download.ts", "src/delete.ts"],
    outdir: "dist/assets", bundle: true, format: "esm", target: "es2023", charset: "utf8",
  }),
  cp("html", "dist", { recursive: true }),
  cp("theme", "dist/assets", { recursive: true }),
  cp("src/up.css", "dist/assets/up.css"),
]);
