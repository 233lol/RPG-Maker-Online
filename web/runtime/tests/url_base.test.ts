import test from "node:test";
import assert from "node:assert/strict";
import {
  rewritePathModeAssetUrl,
  rewritePathModeCss,
  rewritePathModeHtml,
  rewritePathModeSrcset,
  installPathModeAssetRewrite,
  installAssetUrlRewrite,
  rewriteGameAssetHtml,
  rewriteGameAssetCss,
  stripAssetVersion,
} from "../src/url_base.ts";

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
  ]) {
    assert.equal(rewritePathModeAssetUrl(url, base), url, url);
  }
  assert.equal(rewritePathModeAssetUrl("/assets/index.js", base), base + "/assets/index.js");
  assert.equal(rewritePathModeAssetUrl("/cheat/init/import.js", base), base + "/cheat/init/import.js");
  assert.equal(rewritePathModeAssetUrl("/img/a.png", ""), "/img/a.png");

  // Custom -game-path-prefix deployments derive the reserved route prefix
  // from the configured base instead of hardcoding /play.
  const customBase = "/games/abc123";
  assert.equal(rewritePathModeAssetUrl("/play/foo.png", customBase), customBase + "/play/foo.png");
  assert.equal(rewritePathModeAssetUrl("/games/other/x.png", customBase), "/games/other/x.png");
  assert.equal(rewritePathModeAssetUrl("/games/abc123/img.png", customBase), customBase + "/img.png");
  assert.equal(rewritePathModeAssetUrl("/api/v1/status", customBase), "/api/v1/status");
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
    assert.equal(img.src, "/play/key1/assets/manager.js");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
});

test("rewritePathModeHtml prefixes root-absolute attributes and style urls", () => {
  const base = "/play/key1";
  const html =
    '<link rel="stylesheet" href="/ui/theme.css">' +
    '<img src="/img/a.png" srcset="/img/a.png 1x, img/b.png 2x">' +
    '<video poster="/img/p.png" src="video/loop.mp4"></video>' +
    '<div style="background-image:url(/img/bg.png)"></div>' +
    '<a href="/some/link">x</a><script src="/api/v1/status"></script>';
  const out = rewritePathModeHtml(html, base);
  assert.ok(out.includes('href="/play/key1/ui/theme.css"'));
  assert.ok(out.includes('src="/play/key1/img/a.png"'));
  assert.ok(out.includes('srcset="/play/key1/img/a.png 1x, img/b.png 2x"'));
  assert.ok(out.includes('poster="/play/key1/img/p.png"'));
  assert.ok(out.includes('src="video/loop.mp4"'));
  assert.ok(out.includes("url(/play/key1/img/bg.png)"));
  assert.ok(out.includes('<a href="/some/link">'), "anchor links should stay untouched");
  assert.ok(out.includes('src="/api/v1/status"'));
  assert.equal(rewritePathModeSrcset("/a.png 1x, /b.png 2x", base), "/play/key1/a.png 1x, /play/key1/b.png 2x");
  assert.equal(
    rewritePathModeSrcset("data:image/png;base64,AAAA 1x, /img/hd.png 2x", base),
    "data:image/png;base64,AAAA 1x, /play/key1/img/hd.png 2x"
  );
  assert.equal(rewritePathModeSrcset("/img/a,b.png 2x, /img/c.png 3x", base), "/play/key1/img/a,b.png 2x, /play/key1/img/c.png 3x");
  assert.equal(rewritePathModeHtml("<p>no urls</p>", base), "<p>no urls</p>");
  assert.equal(rewritePathModeHtml(html, ""), html);
});

test("installPathModeAssetRewrite covers more DOM properties, inline styles and dynamic HTML", () => {
  const prevWindow = (globalThis as any).window;
  const prevDocument = (globalThis as any).document;
  class FakeLink {
    value = "";
    get href() {
      return this.value;
    }
    set href(v: string) {
      this.value = v;
    }
  }
  class FakeVideo {
    value = "";
    get poster() {
      return this.value;
    }
    set poster(v: string) {
      this.value = v;
    }
  }
  class FakeImageEl {
    srcValue = "";
    srcsetValue = "";
    get src() {
      return this.srcValue;
    }
    set src(v: string) {
      this.srcValue = v;
    }
    get srcset() {
      return this.srcsetValue;
    }
    set srcset(v: string) {
      this.srcsetValue = v;
    }
  }
  class FakeStyleDecl {
    private bg = "";
    props: Record<string, string> = {};
    get backgroundImage() {
      return this.bg;
    }
    set backgroundImage(v: string) {
      this.bg = v;
    }
    setProperty(k: string, v: string) {
      this.props[k] = v;
    }
  }
  class FakeElement {
    tagName = "DIV";
    html = "";
    attrs: Record<string, string> = {};
    inserted = "";
    get innerHTML() {
      return this.html;
    }
    set innerHTML(v: string) {
      this.html = v;
    }
    setAttribute(k: string, v: string) {
      this.attrs[k] = v;
    }
    insertAdjacentHTML(_pos: string, v: string) {
      this.inserted = v;
    }
  }
  class FakeShadowRoot {
    html = "";
    get innerHTML() {
      return this.html;
    }
    set innerHTML(v: string) {
      this.html = v;
    }
  }
  function FakeAudio(src?: string) {
    (this as any).src = src;
  }
  function FakeImageCtor(src?: string) {
    (this as any).src = src;
  }
  const fakeDoc = {
    written: [] as string[],
    write(...args: string[]) {
      this.written.push(args.join(""));
    },
    writeln(...args: string[]) {
      this.written.push(args.join("") + "\n");
    },
  };
  (globalThis as any).window = {
    fetch: async () => ({ ok: true }),
    HTMLImageElement: FakeImageEl,
    HTMLVideoElement: FakeVideo,
    HTMLLinkElement: FakeLink,
    CSSStyleDeclaration: FakeStyleDecl,
    Element: FakeElement,
    ShadowRoot: FakeShadowRoot,
    Audio: FakeAudio,
    Image: FakeImageCtor,
    document: fakeDoc,
  };
  (globalThis as any).document = fakeDoc;
  try {
    installPathModeAssetRewrite("/play/key1");
    installPathModeAssetRewrite("/play/key1");
    const link = new FakeLink();
    link.href = "/ui/theme.css";
    assert.equal(link.href, "/play/key1/ui/theme.css");
    const video = new FakeVideo();
    video.poster = "/img/p.png";
    assert.equal(video.poster, "/play/key1/img/p.png");
    const img = new FakeImageEl();
    img.srcset = "/img/a.png 1x, /img/b.png 2x";
    assert.equal(img.srcset, "/play/key1/img/a.png 1x, /play/key1/img/b.png 2x");

    const el = new FakeElement();
    el.innerHTML = '<img src="/img/x.png" srcset="/img/y.png 2x">';
    assert.ok(el.innerHTML.includes("/play/key1/img/x.png"));
    assert.ok(el.innerHTML.includes("/play/key1/img/y.png"));
    el.insertAdjacentHTML("beforeend", '<div style="background:url(/img/z.png)"></div>');
    assert.ok(el.inserted.includes("url(/play/key1/img/z.png)"));
    el.setAttribute("src", "/img/s.png");
    assert.equal(el.attrs.src, "/play/key1/img/s.png");
    el.setAttribute("style", "background:url('/img/t.png')");
    assert.equal(el.attrs.style, "background:url('/play/key1/img/t.png')");
    el.setAttribute("data-src", "/img/keep.png");
    assert.equal(el.attrs["data-src"], "/img/keep.png");

    const shadow = new FakeShadowRoot();
    shadow.innerHTML = '<img src="/img/sh.png">';
    assert.ok(shadow.innerHTML.includes("/play/key1/img/sh.png"));

    const decl = new FakeStyleDecl();
    decl.backgroundImage = "url(/img/w.png)";
    assert.equal(decl.backgroundImage, "url(/play/key1/img/w.png)");
    decl.setProperty("background-image", "url('/img/v.png')");
    assert.equal(decl.props["background-image"], "url('/play/key1/img/v.png')");

    const audio = new (globalThis as any).window.Audio("/audio/a.ogg");
    assert.equal(audio.src, "/play/key1/audio/a.ogg");
    const image = new (globalThis as any).window.Image("/img/ctor.png");
    assert.equal(image.src, "/play/key1/img/ctor.png");

    fakeDoc.write('<img src="/img/dw.png">');
    assert.ok(fakeDoc.written[0].includes("/play/key1/img/dw.png"));
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevDocument === undefined) delete (globalThis as any).document;
    else (globalThis as any).document = prevDocument;
  }
});

test("installPathModeAssetRewrite rewrites URL objects and preserves Image arguments", () => {
  const prevWindow = (globalThis as any).window;
  const prevLocation = (globalThis as any).location;
  (globalThis as any).location = { href: "http://game.local/play/key1/index.html" };
  class FakeImage {
    value = "";
    get src() {
      return this.value;
    }
    set src(v: any) {
      this.value = typeof v === "string" ? v : v.href;
    }
  }
  const ctorCalls: any[][] = [];
  function FakeImageCtor(...args: any[]) {
    ctorCalls.push(args);
    (this as any).src = args[0];
  }
  (globalThis as any).window = { fetch: async () => ({ ok: true }), HTMLImageElement: FakeImage, Image: FakeImageCtor };
  try {
    installPathModeAssetRewrite("/play/key1");
    const img = new FakeImage();
    img.src = new URL("http://game.local/img/a.png");
    assert.equal(img.src, "http://game.local/play/key1/img/a.png");
    const created = new (globalThis as any).window.Image("/img/a.png", 320, 240);
    assert.equal(created.src, "/play/key1/img/a.png");
    assert.deepEqual(ctorCalls, [["/play/key1/img/a.png", 320, 240]]);
    const fromUrl = new (globalThis as any).window.Image(new URL("http://game.local/img/b.png"));
    assert.equal(fromUrl.src, "http://game.local/play/key1/img/b.png");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevLocation === undefined) delete (globalThis as any).location;
    else (globalThis as any).location = prevLocation;
  }
});

test("versioned asset rewrite tags relative and root-absolute URLs", () => {
  const prevWindow = (globalThis as any).window;
  const prevLocation = (globalThis as any).location;
  const calls: string[] = [];
  (globalThis as any).location = { href: "http://game.local/index.html" };
  class FakeXHR {
    open(_method: string, url: any) {
      calls.push(String(url));
    }
  }
  (globalThis as any).XMLHttpRequest = FakeXHR;
  (globalThis as any).window = { fetch: async () => ({ ok: true }) };
  try {
    installAssetUrlRewrite({ version: "42" });
    const xhr = new FakeXHR();
    xhr.open("GET", "data/Map001.json", true);
    xhr.open("GET", "/img/a.png?x=1#f", true);
    xhr.open("GET", "/api/v1/status", true);
    xhr.open("GET", "data/System.json?rmo_v=1", true);
    xhr.open("GET", "https://cdn.example.com/a.png", true);
    assert.deepEqual(calls, [
      "data/Map001.json?rmo_v=42",
      "/img/a.png?x=1&rmo_v=42#f",
      "/api/v1/status",
      "data/System.json?rmo_v=42",
      "https://cdn.example.com/a.png",
    ]);
  } finally {
    delete (globalThis as any).XMLHttpRequest;
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
    if (prevLocation === undefined) delete (globalThis as any).location;
    else (globalThis as any).location = prevLocation;
  }
  const html = rewriteGameAssetHtml(
    `<script src="js/a.js"></script><link rel="stylesheet" href="css/a.css"><img srcset="img/a.png 1x, /img/b.png 2x">`,
    "",
    "42"
  );
  assert.ok(html.includes(`src="js/a.js?rmo_v=42"`));
  assert.ok(html.includes(`href="css/a.css?rmo_v=42"`));
  assert.ok(html.includes(`img/a.png?rmo_v=42 1x`));
  assert.ok(html.includes(`/img/b.png?rmo_v=42 2x`));
  const css = rewriteGameAssetCss(`.a{background:url(../img/a.png)}`, "", "42");
  assert.equal(css, `.a{background:url(../img/a.png?rmo_v=42)}`);
});

test("versioned script URLs keep document.currentScript.src compatible", () => {
  const prevWindow = (globalThis as any).window;
  class FakeScript {
    value = "";
    get src() {
      return this.value;
    }
    set src(v: string) {
      this.value = v;
    }
  }
  (globalThis as any).window = { HTMLScriptElement: FakeScript };
  try {
    installAssetUrlRewrite({ version: "42" });
    const script = new FakeScript();
    script.src = "/js/plugins/Example.js";
    assert.equal(script.src, "/js/plugins/Example.js");
    script.value = "http://game.local/js/plugins/Example.js?rmo_v=42";
    assert.equal(script.src, "http://game.local/js/plugins/Example.js");
    script.value = "http://game.local/js/plugins/Example.js?x=1&rmo_v=42#frag";
    assert.equal(script.src, "http://game.local/js/plugins/Example.js?x=1#frag");
  } finally {
    if (prevWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = prevWindow;
  }
  assert.equal(stripAssetVersion("js/a.js?rmo_v=42"), "js/a.js");
  assert.equal(stripAssetVersion("js/a.js?rmo_v=42&x=1"), "js/a.js?x=1");
  assert.equal(stripAssetVersion("js/a.js?x=1"), "js/a.js?x=1");
});

test("url_base handles whitespace, dot segments, srcset edge cases and HTML attribute boundaries", () => {
  const base = "/play/key";
  assert.equal(rewritePathModeAssetUrl(" /img/a.png", base), "/play/key/img/a.png");
  assert.equal(rewritePathModeAssetUrl("/img/../../../api/v1/status", base), "/img/../../../api/v1/status");
  assert.equal(rewritePathModeAssetUrl("/img/../../play/key/img/a.png", base), "/play/key/img/a.png");
  assert.equal(rewritePathModeSrcset("/a.png, /b.png", base), "/play/key/a.png, /play/key/b.png");
  assert.equal(
    rewritePathModeSrcset("data:image/png;base64,AAAA, /img/b.png 2x", base),
    "data:image/png;base64,AAAA, /play/key/img/b.png 2x"
  );
  assert.equal(rewritePathModeSrcset(" /img/a.png 1x", base), "/play/key/img/a.png 1x");
  const html = rewritePathModeHtml(
    '<img data-src="/img/keep.png" src="/img/a.png" data-poster="/img/p.png">' +
      "<div title=\"src='/img/text.png'\"></div>" +
      '<div style="background:url(/img/bg.png)"></div>',
    base
  );
  assert.ok(html.includes('data-src="/img/keep.png"'));
  assert.ok(html.includes('data-poster="/img/p.png"'));
  assert.ok(html.includes("title=\"src='/img/text.png'\""));
  assert.ok(html.includes('src="/play/key/img/a.png"'));
  assert.ok(html.includes("url(/play/key/img/bg.png)"));
  const versioned = rewriteGameAssetHtml('<script src="/play/key/_rmo/runtime.js"></script>', base, "42");
  assert.equal(versioned, '<script src="/play/key/_rmo/runtime.js"></script>');
});
