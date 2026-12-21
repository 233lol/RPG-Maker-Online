import test from "node:test";
import assert from "node:assert/strict";
import { Buffer } from "buffer";
import { createFS } from "../src/fs.ts";
import { VirtualFS } from "../src/vfs.ts";

function makeFS() {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const warnings: string[] = [];
  const fs = createFS(vfs, (m) => warnings.push(m));
  return { vfs, fs, warnings };
}

test("fs fd read/write/fstat/ftruncate shims work", () => {
  const { fs } = makeFS();
  const p = "/rpg/www/save/test.bin";
  const fd = fs.openSync(p, "w+");
  assert.equal(fs.writeSync(fd, "hello"), 5);
  assert.equal(fs.writeSync(fd, Buffer.from([33]), 0, 1, 0), 1);
  assert.equal(fs.fstatSync(fd).size, 5);
  const buf = Buffer.alloc(3);
  assert.equal(fs.readSync(fd, buf, 0, 3, 1), 3);
  assert.equal(buf.toString(), "ell");
  fs.ftruncateSync(fd, 2);
  assert.equal(fs.fstatSync(fd).size, 2);
  fs.closeSync(fd);
});

test("fs.promises.open returns a FileHandle", async () => {
  const { fs } = makeFS();
  const fh = await fs.promises.open("/rpg/www/config.rpgsave", "w+");
  await fh.writeFile("abc", "utf8");
  assert.equal(await fh.readFile("utf8"), "abc");
  await fh.truncate(1);
  assert.equal((await fh.stat()).size, 1);
  await fh.close();
  await assert.rejects(() => fh.stat());
});

test("fs stream shims read and write save files", async () => {
  const { fs, vfs } = makeFS();
  const p = "/rpg/www/save/stream.txt";
  await new Promise<void>((resolve, reject) => {
    const ws = fs.createWriteStream(p);
    ws.on("error", reject);
    ws.on("finish", () => resolve());
    ws.write("abc");
    ws.end("def");
  });
  assert.equal(new TextDecoder().decode(vfs.readFileBytes(p) || new Uint8Array()), "abcdef");

  const chunks = await new Promise<string[]>((resolve, reject) => {
    const out: string[] = [];
    const rs = fs.createReadStream(p, { encoding: "utf8", highWaterMark: 2 });
    rs.on("error", reject);
    rs.on("data", (c: any) => out.push(String(c)));
    rs.on("end", () => resolve(out));
  });
  assert.deepEqual(chunks, ["ab", "cd", "ef"]);
});

test("fs utimesSync updates stable virtual mtimes", () => {
  const { fs } = makeFS();
  const p = "/rpg/www/save/time.rpgsave";
  fs.writeFileSync(p, "x");
  const first = fs.statSync(p).mtimeMs;
  assert.equal(fs.statSync(p).mtimeMs, first);
  fs.utimesSync(p, new Date(1000), new Date(5000));
  assert.equal(fs.statSync(p).mtimeMs, 5000);
});
