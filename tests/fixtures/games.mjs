// Generates minimal synthetic MV/MZ game directories for tests that only need
// valid detection metadata, static assets and desktop save folders.
import fs from "node:fs";
import path from "node:path";

function write(root, rel, content) {
  const p = path.join(root, rel);
  fs.mkdirSync(path.dirname(p), { recursive: true });
  fs.writeFileSync(p, content);
}

function baseIndex(dirName, engine) {
  return `<!doctype html><html><head><meta charset="utf-8"><title>${dirName}</title>
<link rel="stylesheet" href="css/game.css"></head><body><div class="fixture-bg">fixture</div>
<script src="js/${engine === "mv" ? "rpg_core.js" : "rmmz_core.js"}"></script>
</body></html>`;
}

const PIXEL_PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
  "base64"
);
const FIXTURE_CSS = ".fixture-bg { background-image: url(/img/pixel.png); }";

export function createFixtureGames(root) {
  const mvRoot = path.join(root, "FixtureMV");
  write(mvRoot, "package.json", JSON.stringify({ name: "fixture-mv", version: "1.0.0", window: { title: "Fixture MV" } }));
  write(mvRoot, "www/index.html", baseIndex("FixtureMV", "mv"));
  write(mvRoot, "www/css/game.css", FIXTURE_CSS);
  write(mvRoot, "www/img/pixel.png", PIXEL_PNG);
  write(mvRoot, "www/js/rpg_core.js", "window.RPGMAKER_NAME='MV';");
  write(mvRoot, "www/data/System.json", JSON.stringify({ gameTitle: "Fixture MV" }));
  write(mvRoot, "www/data/Actors.json", JSON.stringify([null, { name: "Alice" }, { name: "Bob" }]));
  write(mvRoot, "www/data/MapInfos.json", JSON.stringify([null, { id: 1, name: "Start" }, { id: 2, name: "Forest" }]));
  write(mvRoot, "www/save/file1.rpgsave", "desktop-save-mv");

  const mzRoot = path.join(root, "FixtureMZ");
  write(mzRoot, "package.json", JSON.stringify({ name: "fixture-mz", version: "1.0.0", window: { title: "Fixture MZ" } }));
  write(mzRoot, "index.html", baseIndex("FixtureMZ", "mz"));
  write(mzRoot, "css/game.css", FIXTURE_CSS);
  write(mzRoot, "img/pixel.png", PIXEL_PNG);
  write(mzRoot, "js/rmmz_core.js", "window.RPGMAKER_NAME='MZ';");
  write(mzRoot, "data/System.json", JSON.stringify({ gameTitle: "Fixture MZ" }));
  write(mzRoot, "data/Actors.json", JSON.stringify([null, { name: "Rex" }]));
  write(mzRoot, "data/MapInfos.json", JSON.stringify([null, { id: 1, name: "Village" }]));
  write(mzRoot, "save/file1.rmmzsave", "desktop-save-mz");

  return { root, mvRoot, mzRoot };
}
