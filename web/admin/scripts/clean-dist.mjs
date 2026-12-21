// Clears web/admin/dist before a Vite build while preserving the tracked
// placeholder that keeps go:embed patterns valid in a fresh checkout.
import { existsSync, readdirSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const dist = join(dirname(fileURLToPath(import.meta.url)), "..", "dist");
if (!existsSync(dist)) process.exit(0);
for (const entry of readdirSync(dist)) {
  if (entry === "placeholder.txt") continue;
  rmSync(join(dist, entry), { recursive: true, force: true });
}
