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
  assert.equal(await fh.readFile("utf8"), "");
  const fhRead = await fs.promises.open("/rpg/www/config.rpgsave", "r");
  assert.equal(await fhRead.readFile("utf8"), "abc");
  await fhRead.close();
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

test("fs write fd/r+/append semantics and directory errors match Node", () => {
  const { fs, vfs } = makeFS();
  const p = "/rpg/www/save/semantics.txt";
  fs.writeFileSync(p, "abcdef");
  fs.writeFileSync(p, "XY", { flag: "r+" });
  assert.equal(fs.readFileSync(p, "utf8"), "XYcdef");

  const fd = fs.openSync(p, "r+");
  fs.writeFileSync(fd, "Q");
  assert.equal(fs.readFileSync(p, "utf8"), "QYcdef");
  assert.equal(fs.readFileSync(fd, "utf8"), "Ycdef");
  fs.writeFileSync(fd, "ZZ");
  assert.equal(fs.readFileSync(p, "utf8"), "QYcdefZZ");
  fs.closeSync(fd);

  fs.writeFileSync(p, "abcdef");
  fs.appendFileSync(p, "XY", { flag: "w" });
  assert.equal(fs.readFileSync(p, "utf8"), "XY");
  fs.appendFileSync(p, "Z");
  assert.equal(fs.readFileSync(p, "utf8"), "XYZ");

  const dir = "/rpg/www/save/adir";
  fs.mkdirSync(dir, { recursive: true });
  assert.throws(() => fs.writeFileSync(dir, "x"), /EISDIR/);
  assert.throws(() => fs.readFileSync(dir), /EISDIR/);
  assert.throws(() => fs.appendFileSync(dir, "x"), /EISDIR/);
  assert.throws(() => fs.copyFileSync(p, dir), /EISDIR/);
  void vfs;
});

test("fs mkdirSync recursive/non-recursive and rmdir non-empty semantics", () => {
  const { fs } = makeFS();
  assert.throws(() => fs.mkdirSync("/rpg/www/newdir/child"), /ENOENT/);
  fs.mkdirSync("/rpg/www/newdir", { recursive: true });
  assert.throws(() => fs.mkdirSync("/rpg/www/newdir"), /EEXIST/);
  assert.equal(fs.mkdirSync("/rpg/www/newdir", { recursive: true }), undefined);
  assert.equal(fs.mkdirSync("/rpg/www/newdir/a/b", { recursive: true }), "/rpg/www/newdir/a");
  fs.writeFileSync("/rpg/www/newdir/a/b/file.txt", "x");
  assert.throws(() => fs.rmdirSync("/rpg/www/newdir/a"), /ENOTEMPTY/);
  fs.unlinkSync("/rpg/www/newdir/a/b/file.txt");
  fs.rmdirSync("/rpg/www/newdir/a/b");
  fs.rmdirSync("/rpg/www/newdir/a");
});

test("fs treats trailing-slash directories as existing for MV/MZ save paths", () => {
  const { fs } = makeFS();
  const saveDir = "/rpg/www/save/";
  assert.equal(fs.existsSync(saveDir), true);
  assert.equal(fs.statSync(saveDir).isDirectory(), true);
  assert.deepEqual(fs.readdirSync(saveDir), []);
  assert.throws(() => fs.mkdirSync(saveDir), /EEXIST/);
  assert.equal(fs.mkdirSync(saveDir, { recursive: true }), undefined);

  // Simulate StorageManager.saveToLocalFile: existsSync(dir) skips mkdirSync,
  // then writes the save file built by concatenating the trailing-slash dir.
  if (!fs.existsSync(saveDir)) fs.mkdirSync(saveDir);
  fs.writeFileSync(saveDir + "file1.rpgsave", "save-data");
  assert.equal(fs.existsSync(saveDir + "file1.rpgsave"), true);
  assert.equal(fs.readFileSync(saveDir + "file1.rpgsave", "utf8"), "save-data");

  fs.mkdirSync("/rpg/www/tmp/", { recursive: true });
  assert.equal(fs.existsSync("/rpg/www/tmp/"), true);
  assert.equal(fs.statSync("/rpg/www/tmp/").isDirectory(), true);
  assert.throws(() => fs.mkdirSync("/rpg/www/tmp/"), /EEXIST/);
  assert.deepEqual(fs.readdirSync("/rpg/www/tmp/"), []);
});

test("fs resolves relative paths against the process cwd", async () => {
  const { setCwd } = await import("../src/path.ts");
  const { fs, vfs } = makeFS();
  setCwd("/rpg");
  fs.mkdirSync("/rpg/data", { recursive: true });
  fs.writeFileSync("data/rel.txt", "hello");
  assert.equal(new TextDecoder().decode(vfs.readFileBytes("/rpg/data/rel.txt")!), "hello");
  assert.equal(fs.readFileSync("data/rel.txt", "utf8"), "hello");
  setCwd("/rpg");
});

test("fs realpath resolves symlinks and rejects missing targets", async () => {
  const { fs } = makeFS();
  const { setCwd } = await import("../src/path.ts");
  fs.mkdirSync("/rpg/www/save", { recursive: true });
  fs.writeFileSync("/rpg/www/save/real.txt", "hello");
  fs.symlinkSync("real.txt", "/rpg/www/save/link.txt");
  assert.equal(fs.realpathSync("/rpg/www/save/link.txt"), "/rpg/www/save/real.txt");
  assert.equal(fs.realpathSync("/rpg/www/save/real.txt"), "/rpg/www/save/real.txt");
  assert.throws(() => fs.realpathSync("/rpg/www/save/missing.txt"), /ENOENT/);
  setCwd("/rpg");
  fs.writeFileSync("rel.txt", "x");
  assert.equal(fs.realpathSync("./rel.txt"), "/rpg/rel.txt");
  setCwd("/rpg");
});

test("fs streams decode split UTF-8, skip symlink loops and watch root/trailing paths", async () => {
  const { fs, vfs } = makeFS();
  const p = "/rpg/www/save/utf8.txt";
  const text = "你好世界ab";
  fs.writeFileSync(p, text);
  const chunks: string[] = [];
  await new Promise<void>((resolve, reject) => {
    const rs = fs.createReadStream(p, { encoding: "utf8", highWaterMark: 2 });
    rs.on("error", reject);
    rs.on("data", (c: any) => chunks.push(String(c)));
    rs.on("end", () => resolve());
  });
  assert.equal(chunks.join(""), text);

  const { NodeStringDecoder } = await import("../src/nw_shims.ts");
  assert.equal(new NodeStringDecoder("latin1").write(new Uint8Array([0x80, 0xff])), "\u0080\u00ff");
  assert.equal(new NodeStringDecoder("ascii").write(new Uint8Array([0xc1])), "A");
  const bom = new Uint8Array([0xef, 0xbb, 0xbf, 0x61]);
  assert.equal(new NodeStringDecoder("utf8").end(bom), "\ufeffa");

  // Symlink cycle must not hang recursive readdir or cpSync.
  vfs.mkdir("/rpg/www/scratch/loop");
  vfs.symlink("..", "/rpg/www/scratch/loop/up");
  const entries = fs.readdirSync("/rpg/www/scratch/loop", { recursive: true, withFileTypes: true }) as any[];
  assert.ok(entries.some((e) => e.name === "up"));
  fs.cpSync("/rpg/www/scratch/loop", "/rpg/www/scratch/loop-copy", { recursive: true });
  assert.equal(fs.lstatSync("/rpg/www/scratch/loop-copy/up").isSymbolicLink(), true);

  const events: string[] = [];
  const watch = fs.watch("/", { recursive: true }, (_ev: string, name: string) => events.push(name));
  fs.writeFileSync("/rpg/www/scratch/trailing.txt", "x");
  await new Promise((r) => setTimeout(r, 5));
  watch.close();
  assert.ok(events.some((n) => n.endsWith("trailing.txt")));
});
