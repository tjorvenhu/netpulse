import { createReadStream, existsSync, statSync } from "node:fs";
import { cp } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

const here = path.dirname(fileURLToPath(import.meta.url));
const assets = path.resolve(here, "../assets");
const outDir = path.resolve(here, "../.cache/harness");

const TYPES: Record<string, string> = { ".webp": "image/webp", ".json": "application/json" };

/** Serves packages/globe/assets under /globe, the way a host app does from its public folder. */
function globeAssets(): Plugin {
  return {
    name: "netpulse-globe-assets",
    configureServer(server) {
      server.middlewares.use("/globe", (request, response, next) => {
        const name = path.basename(decodeURIComponent((request.url ?? "").split("?")[0] ?? ""));
        const file = path.join(assets, name);
        if (!name || !existsSync(file) || !statSync(file).isFile()) return next();
        response.setHeader("Content-Type", TYPES[path.extname(file)] ?? "application/octet-stream");
        response.setHeader("Cache-Control", "no-cache");
        createReadStream(file).pipe(response);
      });
    },
    async closeBundle() {
      await cp(assets, path.join(outDir, "globe"), { recursive: true });
    },
  };
}

export default defineConfig({
  root: here,
  plugins: [react(), globeAssets()],
  server: { host: "127.0.0.1", port: Number(process.env["GLOBE_HARNESS_PORT"] ?? 5273), strictPort: false, fs: { allow: [path.resolve(here, "../../..")] } },
  build: { outDir, emptyOutDir: true, chunkSizeWarningLimit: 900 },
});
