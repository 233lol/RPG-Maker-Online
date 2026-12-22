import test from "node:test";
import assert from "node:assert/strict";
import { rewritePathModeAssetUrl, rewritePathModeCss, installPathModeAssetRewrite } from "../src/url_base.ts";

test("rewritePathModeCss prefixes root-absolute url() and @import references", () => {
  const base = "/play/key1";
  const css = [
    `.a { background: url(/img/a.png); }`,
    `.b { background: url("/audio/b.ogg?v=1"); }`,
    `.c { background: url('/data/c.json'); }`,
    `.d { background: url(data:image/png;base64,AAA); }`,
    `.e { background: url(https://cdn.example.com/x.png); }`,
    `.f { background: url(/play/key1/img/already.png); }`,
    `.g { background: url(/api/v1/status); }`,
    `.h { background: url(relative.png); }`,
    `@import "/ui/theme.css";`,
    `@import url(/data/x.css);`,
  ].join("\n");
  const out = rewritePathModeCss(css, base);
  assert.ok(out.includes(`url(/play/key1/img/a.png)`));
  assert.ok(out.includes(`url("/play/key1/audio/b.ogg?v=1")`));
  assert.ok(out.includes(`url('/play/key1/data/c.json')`));
  assert.ok(out.includes(`url(data:image/png;base64,AAA)`));
  assert.ok(out.includes(`url(https://cdn.example.com/x.png)`));
  assert.ok(out.includes(`url(/play/key1/img/already.png)`));
  assert.ok(out.includes(`url(/api/v1/status)`));
  assert.ok(out.includes(`url(relative.png)`));
  assert.ok(out.includes(`@import "/play/key1/ui/theme.css"`));
  assert.ok(out.includes(`@import url(/play/key1/data/x.css)`));
  assert.equal(rewritePathModeCss(css, ""), css);
});

test("rewritePathModeAssetUrl prefixes root-absolute asset paths", () => {
  assert.equal(rewritePathModeAssetUrl("/img/pictures/a.png", "/play/abc123"), "/play/abc123/img/pictures/a.png");
  assert.equal(rewritePathModeAssetUrl("/data/System.json?v=2#x", "/play/abc123/"), "/play/abc123/data/System.json?v=2#x");
  assert.equal(rewritePathModeAssetUrl("/audio/bgm/theme.m4a", "/play/abc123"), "/play/abc123/audio/bgm/theme.m4a");
});

test("rewritePathModeAssetUrl leaves relative, external and manager URLs alone", () => {
  const base = "/play/abc123";
  for (const url of [
    "img/pictures/a.png",
    "js/plugins.js",
    "//cdn.example.com/lib.js",
    "https://cdn.example.com/lib.js",
    "/play/abc123/img/a.png",
    "/play/other/img/a.png",
    "/api/v1/status",
    "/launch/1",
    "/_rmo/api/prefs",
    "/assets/index.js",
  ]) {
    assert.equal(rewritePathModeAssetUrl(url, base), url, url);
  }
  assert.equal(rewritePathModeAssetUrl("/cheat/init/import.js", base), base + "/cheat/init/import.js");
  assert.equal(rewritePathModeAssetUrl("/img/a.png", ""), "/img/a.png");
});

test("rewritePathModeAssetUrl handles same-origin absolute URLs", () => {
  const prev = (globalThis as any).location;
  (globalThis as any).location = { href: "http://localhost:8080/play/abc123/index.html" };
  try {
    assert.equal(
      rewritePathModeAssetUrl("http://localhost:8080/img/a.png?x=1", "/play/abc123"),
      "http://localhost:8080/play/abc123/img/a.png?x=1"
    );
    assert.equal(rewritePathModeAssetUrl("http://localhost:9999/img/a.png", "/play/abc123"), "http://localhost:9999/img/a.png");
  } finally {
    if (prev === undefined) delete (globalThis as any).location;
    else (globalThis as any).location = prev;
  }
});

test("installPathModeAssetRewrite wraps XHR open once and rewrites URLs", () => {
  const prevXHR = (globalThis as any).XMLHttpRequest;
  const prevWindow = (globalThis as any).window;
  class FakeXHR {
    opened: any[] = [];
    open(method: string, url: any, ...rest: any[]) {
      this.opened.push([method, url, ...rest]);
    }
  }
  (globalThis as any).XMLHttpRequest = FakeXHR;
  (globalThis as any).window = { fetch: async () => ({ ok: true }) };
  try {
    installPathModeAssetRewrite("/play/key1");
    installPathModeAssetRewrite("/play/key1");
    const xhr = new FakeXHR();
    xhr.open("GET", "/img/a.png", true);
    xhr.open("GET", "data/Map001.json", true);
    xhr.open("GET", "/_rmo/api/files", false);
    xhr.open("GET", "/play/key1/audio/a.ogg", true);
    assert.deepEqual(xhr.opened, [
      ["GET", "/play/key1/img/a.png", true],
      ["GET", "data/Map001.json", true],
      ["GET", "/_rmo/api/files", false],
      ["GET", "/play/key1/audio/a.ogg", true],
    ]);
  } finally {
    if (prevXHR === undefined) delete (globalThis as any).XMLHttpRequest;
    else (globalThis as any).XMLHttpRequest = prevXHR;
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("installPathModeAssetRewrite wraps fetch once and rewrites strings and URL objects", async () => {
  const prevWindow = (globalThis as any).window;
  const prevLocation = (globalThis as any).location;
  const calls: any[] = [];
  (globalThis as any).location = { href: "http://game.local/play/key1/index.html" };
  (globalThis as any).window = {
    fetch: async (input: any, init?: any) => {
      calls.push(input instanceof URL ? input.href : input);
      return { ok: true, init };
    },
  };
  try {
    installPathModeAssetRewrite("/play/key1/");
    installPathModeAssetRewrite("/play/key1/");
    const w = (globalThis as any).window;
    await w.fetch("/img/a.png", { method: "GET" });
    await w.fetch(new URL("/data/System.json", "http://game.local/play/key1/"));
    await w.fetch("/_rmo/api/prefs");
    await w.fetch("data/Map001.json");
    assert.deepEqual(calls, [
      "/play/key1/img/a.png",
      "http://game.local/play/key1/data/System.json",
      "/_rmo/api/prefs",
      "data/Map001.json",
    ]);
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevLocation === undefined) delete (globalThis as any).location;
    else (globalThis as any).location = prevLocation;
  }
});

test("installPathModeAssetRewrite wraps CSSStyleSheet CSSOM methods", () => {
  const prevWindow = (globalThis as any).window;
  class FakeSheet {
    rules: string[] = [];
    css = "";
    insertRule(css: string) {
      this.rules.push(css);
      return 0;
    }
    replaceSync(css: string) {
      this.css = css;
    }
  }
  (globalThis as any).window = { fetch: async () => ({ ok: true }), CSSStyleSheet: FakeSheet };
  try {
    installPathModeAssetRewrite("/play/key1");
    installPathModeAssetRewrite("/play/key1");
    const sheet = new FakeSheet();
    sheet.insertRule(".a{background:url(/img/a.png)}");
    sheet.replaceSync(".b{background:url('/data/b.json')}");
    assert.deepEqual(sheet.rules, [".a{background:url(/play/key1/img/a.png)}"]);
    assert.equal(sheet.css, ".b{background:url('/play/key1/data/b.json')}");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("installPathModeAssetRewrite observes open shadow roots", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  const observed: any[] = [];
  class FakeMutationObserver {
    callback: any;
    constructor(cb: any) {
      this.callback = cb;
    }
    observe(target: any) {
      observed.push(target);
    }
  }
  const styleEl = {
    nodeType: 1,
    tagName: "STYLE",
    textContent: ".x{background:url(/img/a.png)}",
  };
  const shadowRoot = {
    nodeType: 11,
    querySelectorAll: (sel: string) => (sel === "style" ? [styleEl] : []),
  };
  class FakeElement {
    attachShadow() {
      return shadowRoot;
    }
  }
  const fakeDocument = { documentElement: {}, querySelectorAll: () => [] };
  (globalThis as any).window = { fetch: async () => ({ ok: true }), MutationObserver: FakeMutationObserver, Element: FakeElement };
  (globalThis as any).document = fakeDocument;
  try {
    installPathModeAssetRewrite("/play/key1");
    const el = new FakeElement();
    assert.equal(el.attachShadow(), shadowRoot);
    assert.ok(observed.includes(shadowRoot), "shadow root should be observed");
    assert.equal(styleEl.textContent, ".x{background:url(/play/key1/img/a.png)}");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("installPathModeAssetRewrite wraps DOM src properties", () => {
  const prevWindow = (globalThis as any).window;
  class FakeImage {
    private value = "";
    get src() {
      return this.value;
    }
    set src(v: string) {
      this.value = v;
    }
  }
  (globalThis as any).window = { HTMLImageElement: FakeImage };
  try {
    installPathModeAssetRewrite("/play/key1");
    const img = new FakeImage();
    img.src = "/img/a.png";
    assert.equal(img.src, "/play/key1/img/a.png");
    img.src = "img/relative.png";
    assert.equal(img.src, "img/relative.png");
    img.src = "/play/key1/img/already.png";
    assert.equal(img.src, "/play/key1/img/already.png");
    img.src = "/assets/manager.js";
    assert.equal(img.src, "/assets/manager.js");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});
