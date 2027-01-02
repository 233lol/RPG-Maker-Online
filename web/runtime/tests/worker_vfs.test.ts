import test from "node:test";
import assert from "node:assert/strict";
import { createWorkerVirtualFS, type WorkerVirtualFSConfig } from "../src/worker_vfs.ts";
import { RMO_WORKER_SAVE } from "../src/worker_protocol.ts";

function makeFakeXhr(routes: Record<string, { status: number; body?: string | Uint8Array; version?: string }>) {
  return class FakeXhr {
    method = "";
    url = "";
    responseType = "";
    status = 0;
    response: any = null;
    responseText = "";
    private _version: string | null = null;
    open(method: string, url: string) {
      this.method = method;
      this.url = url;
    }
    send() {
      const route = routes[this.url];
      if (!route) {
        this.status = 404;
        return;
      }
      this.status = route.status;
      this._version = route.version ?? null;
      if (this.responseType === "arraybuffer") {
        const body = route.body;
        if (typeof body === "string") {
          const b = new TextEncoder().encode(body);
          this.response = b.buffer.slice(b.byteOffset, b.byteOffset + b.byteLength);
        } else if (body instanceof Uint8Array) {
          this.response = body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength);
        } else {
          this.response = new ArrayBuffer(0);
        }
      } else {
        this.responseText = typeof route.body === "string" ? route.body : "";
      }
    }
    getResponseHeader(name: string) {
      return name.toLowerCase() === "x-rmo-version" ? this._version : null;
    }
  };
}

test("parallel worker virtual fs reads assets, directories, metadata and saves over sync XHR", () => {
  const routes = {
    "/play/k/data/Test.json": { status: 200, body: `{"ok":true}` },
    "/play/k/_rmo/api/assets?dir=js": {
      status: 200,
      body: JSON.stringify({
        entries: [
          { name: "plugins", dir: true },
          { name: "main.js", dir: false },
        ],
      }),
    },
    "/play/k/_rmo/api/assets?path=data": { status: 200, body: JSON.stringify({ exists: true, dir: true, size: 0 }) },
    "/play/k/_rmo/api/assets?path=js": { status: 200, body: JSON.stringify({ exists: true, dir: true, size: 0 }) },
    "/play/k/_rmo/api/assets?path=data/Test.json": { status: 200, body: JSON.stringify({ exists: true, dir: false, size: 11 }) },
    "/play/k/_rmo/api/assets?path=missing.txt": { status: 200, body: JSON.stringify({ exists: false }) },
    "/play/k/_rmo/api/assets?path=scenario&root=1": { status: 200, body: JSON.stringify({ exists: true, dir: true, size: 0 }) },
    "/play/k/_rmo/api/assets?dir=scenario&root=1": {
      status: 200,
      body: JSON.stringify({ entries: [{ name: "rplist.sl", dir: false }] }),
    },
    "/play/k/_rmo/api/assets?path=scenario%2Frplist.sl&root=1": {
      status: 200,
      body: JSON.stringify({ exists: true, dir: false, size: 5 }),
    },
    "/play/k/_rmo/api/assets?root=1&raw=1&path=scenario%2Frplist.sl": { status: 200, body: "REPLY" },
    "/play/k/_rmo/api/files/file1.rpgsave": { status: 200, body: "SAVE1", version: "7" },
  };
  const config: WorkerVirtualFSConfig = {
    root: "/rpg",
    webroot: "/rpg/www",
    base: "/play/k",
    apiBase: "/play/k/_rmo/api",
    saves: [{ name: "file1.rpgsave", version: 3 }],
  };
  const posts: any[] = [];
  const warnings: string[] = [];
  const { fs } = createWorkerVirtualFS(config, {
    postMessage: (m) => posts.push(m),
    xhr: makeFakeXhr(routes),
    postWarn: (m) => warnings.push(m),
  });

  assert.equal(fs.readFileSync("/rpg/www/data/Test.json", "utf8"), `{"ok":true}`);
  assert.deepEqual(fs.readdirSync("/rpg/www/js"), ["plugins", "main.js"]);
  assert.equal(fs.statSync("/rpg/www/data/Test.json").size, 11);
  assert.equal(fs.existsSync("/rpg/www/missing.txt"), false);
  assert.equal(fs.existsSync("/rpg/www/data"), true);
  assert.equal(fs.statSync("/rpg/www/data").isDirectory(), true);
  assert.equal(fs.existsSync("/rpg/scenario"), true);
  assert.equal(fs.statSync("/rpg/scenario").isDirectory(), true);
  assert.deepEqual(fs.readdirSync("/rpg/scenario"), ["rplist.sl"]);
  assert.equal(fs.readFileSync("/rpg/scenario/rplist.sl", "utf8"), "REPLY");
  assert.equal(fs.readFileSync("/rpg/www/save/file1.rpgsave", "utf8"), "SAVE1");
  assert.equal(fs.readFileSync("/rpg/www/save/file1.rpgsave", "utf8"), "SAVE1");
  assert.deepEqual(warnings, []);

  fs.writeFileSync("/rpg/www/save/new.rpgsave", "NEW");
  fs.unlinkSync("/rpg/www/save/file1.rpgsave");
  assert.equal(posts.length, 2);
  assert.equal(posts[0].type, RMO_WORKER_SAVE);
  assert.equal(posts[0].name, "new.rpgsave");
  assert.equal(new TextDecoder().decode(posts[0].bytes), "NEW");
  assert.equal(posts[1].type, RMO_WORKER_SAVE);
  assert.equal(posts[1].name, "file1.rpgsave");
  assert.equal(posts[1].bytes, null);
});

test("parallel worker virtual fs handles missing assets and forwards nested save paths", () => {
  const posts: any[] = [];
  const warnings: string[] = [];
  const { fs } = createWorkerVirtualFS(
    { root: "/rpg", webroot: "/rpg/www", base: "", apiBase: "/_rmo/api", saves: [] },
    { postMessage: (m) => posts.push(m), xhr: makeFakeXhr({}), postWarn: (m) => warnings.push(m) }
  );
  assert.equal(fs.existsSync("/rpg/www/data/any.json"), false);
  assert.throws(() => fs.readFileSync("/rpg/www/data/any.json"), /ENOENT/);
  fs.writeFileSync("/rpg/www/save/nested/x.rpgsave", "X");
  assert.deepEqual(warnings, []);
  assert.equal(posts.length, 1);
  assert.equal(posts[0].type, RMO_WORKER_SAVE);
  assert.equal(posts[0].name, "nested/x.rpgsave");
  assert.equal(new TextDecoder().decode(posts[0].bytes), "X");
});
