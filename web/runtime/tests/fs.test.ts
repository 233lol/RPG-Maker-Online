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

test("fs cpSync, opendirSync, mkdtempSync and watch shims work", async () => {
  const { fs } = makeFS();
  const dir = "/rpg/www/save/dir";
  fs.mkdirSync(dir, { recursive: true });
  fs.writeFileSync(dir + "/a.txt", "one");
  fs.writeFileSync(dir + "/b.txt", "two");
  fs.cpSync(dir, dir + "_copy", { recursive: true });
  assert.equal(fs.readFileSync(dir + "_copy/a.txt", "utf8"), "one");
  assert.equal(fs.readFileSync(dir + "_copy/b.txt", "utf8"), "two");

  fs.mkdirSync(dir + "/sub", { recursive: true });
  fs.writeFileSync(dir + "/sub/c.txt", "three");
  fs.cpSync(dir, dir + "_copy", { recursive: true });
  assert.equal(fs.readFileSync(dir + "_copy/sub/c.txt", "utf8"), "three");
  assert.deepEqual((fs.readdirSync(dir + "_copy", { recursive: true }) as string[]).sort(), ["a.txt", "b.txt", "sub", "sub/c.txt"]);
  const entries: string[] = [];
  for await (const ent of fs.opendirSync(dir + "_copy")) entries.push(ent.name);
  assert.deepEqual(entries.sort(), ["a.txt", "b.txt", "sub"]);

  const tmp = fs.mkdtempSync("/tmp/rmo-");
  assert.ok(fs.statSync(tmp).isDirectory());

  const events: string[][] = [];
  const watch = fs.watch(dir + "/a.txt", (ev: string, name: string) => events.push([ev, name]));
  fs.writeFileSync(dir + "/a.txt", "updated");
  const wfEvents: number[][] = [];
  fs.watchFile(dir + "/b.txt", (curr: any, prev: any) => wfEvents.push([curr.size, prev.size]));
  fs.writeFileSync(dir + "/b.txt", "longer");
  await new Promise((r) => setTimeout(r, 5));
  watch.close();
  fs.unwatchFile(dir + "/b.txt");
  assert.deepEqual(events, [["change", "a.txt"]]);
  assert.deepEqual(wfEvents, [[6, 3]]);
});

test("fs symlink, chmod, bigint stat and FileHandle streams work", async () => {
  const { fs } = makeFS();
  const target = "/rpg/www/save/target.txt";
  const link = "/rpg/www/save/link.txt";
  fs.writeFileSync(target, "hello");
  fs.symlinkSync("target.txt", link);
  assert.equal(fs.readlinkSync(link), "target.txt");
  assert.equal(fs.lstatSync(link).isSymbolicLink(), true);
  assert.equal(fs.statSync(link).isFile(), true);
  assert.equal(fs.readFileSync(link, "utf8"), "hello");
  fs.writeFileSync(link, "updated");
  assert.equal(fs.readFileSync(target, "utf8"), "updated");
  fs.chmodSync(target, 0o600);
  const st = fs.statSync(target);
  assert.equal(st.mode & 0o777, 0o600);
  const bst = fs.statSync(target, { bigint: true });
  assert.equal(typeof bst.size, "bigint");
  assert.equal(bst.size, 7n);
  assert.equal(fs.lstatSync(link, { bigint: true }).isSymbolicLink(), true);
  fs.unlinkSync(link);
  assert.equal(fs.existsSync(link), false);
  assert.equal(fs.existsSync(target), true);

  const fh = await fs.promises.open(target, "r");
  const data = await new Promise<string>((resolve, reject) => {
    let out = "";
    const rs = fh.createReadStream({ encoding: "utf8" });
    rs.on("data", (c: any) => (out += c));
    rs.on("end", () => resolve(out));
    rs.on("error", reject);
  });
  assert.equal(data, "updated");
  await fh.close();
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

test("fs.writeSync with explicit position does not advance fd offset", () => {
  const { fs, vfs } = makeFS();
  const p = "/rpg/www/save/pos.bin";
  fs.writeFileSync(p, "abcdef");
  const fd = fs.openSync(p, "r+");
  assert.equal(fs.writeSync(fd, "XY", 2), 2);
  assert.equal(fs.writeSync(fd, "Z"), 1);
  fs.closeSync(fd);
  assert.equal(new TextDecoder().decode(vfs.readFileBytes(p) || new Uint8Array()), "ZbXYef");
});

test("fs writeFileSync flags and write streams honor modes and start positions", () => {
  const { fs, vfs } = createFSVfsForFlags();
  const p = "/rpg/www/save/flags.bin";
  fs.writeFileSync(p, "one");
  fs.writeFileSync(p, "two", { flag: "a" });
  assert.equal(new TextDecoder().decode(vfs.readFileBytes(p) || new Uint8Array()), "onetwo");
  assert.throws(() => fs.writeFileSync(p, "x", { flag: "wx" }), /EEXIST/);
  assert.throws(() => fs.writeFileSync("/rpg/www/save/missing.bin", "x", { flag: "r+" }), /ENOENT/);

  const fd = fs.openSync(p, "r+");
  const ws = fs.createWriteStream(p, { flags: "r+", start: 3 });
  ws.write("TWO");
  ws.end();
  fs.closeSync(fd);
  assert.equal(new TextDecoder().decode(vfs.readFileBytes(p) || new Uint8Array()), "oneTWO");
});

function createFSVfsForFlags() {
  const vfs = new VirtualFS("/rpg", "/rpg/www", [], () => null);
  const fs = createFS(vfs, () => {});
  return { fs, vfs };
}
