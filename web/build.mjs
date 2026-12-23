import { build } from "esbuild";
import { cp, mkdir, rm } from "node:fs/promises";

await rm("dist", { recursive: true, force: true });
await mkdir("dist/assets", { recursive: true });
await Promise.all([
  build({
    entryPoints: ["src/upload.ts", "src/download.ts", "src/delete.ts", "src/report.ts"],
    outdir: "dist/assets", bundle: true, format: "esm",
    banner: { js: "/* PrivateUpload, AGPL-3.0-only. Includes @noble/hashes and qr, MIT: see /assets/LICENSE-noble-hashes.txt and /assets/LICENSE-qr.txt */" },
    target: "es2023", charset: "utf8",
  }),
  cp("html", "dist", { recursive: true }),
  cp("theme", "dist/assets", { recursive: true }),
  cp("node_modules/@noble/hashes/LICENSE", "dist/assets/LICENSE-noble-hashes.txt"),
  cp("node_modules/qr/LICENSE-MIT", "dist/assets/LICENSE-qr.txt"),
  cp("src/up.css", "dist/assets/up.css"),
]);
