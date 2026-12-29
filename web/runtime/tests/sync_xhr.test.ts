import test from "node:test";
import assert from "node:assert/strict";
import { syncXhrRequest } from "../src/sync_xhr.ts";

test("syncXhrRequest falls back to x-user-defined text when synchronous arraybuffer is rejected", () => {
  class DocumentLikeXhr {
    status = 0;
    responseText = "";
    mime = "";
    open() {}
    overrideMimeType(mime: string) {
      this.mime = mime;
    }
    send() {
      this.status = 200;
      // 0x00, 0x41, 0x80 (mapped to U+F780), 0xff (mapped to U+F7FF)
      this.responseText = String.fromCharCode(0x00, 0x41, 0xf780, 0xf7ff);
    }
    getResponseHeader(name: string) {
      return name.toLowerCase() === "x-rmo-version" ? "7" : null;
    }
  }
  // Chromium throws synchronously when setting responseType on a sync XHR in a document.
  Object.defineProperty(DocumentLikeXhr.prototype, "responseType", {
    configurable: true,
    get() {
      return "";
    },
    set(_value: string) {
      throw new Error("The response type cannot be changed for synchronous requests made from a document.");
    },
  });
  const res = syncXhrRequest("/play/k/data/System.json", { binary: true, xhr: DocumentLikeXhr });
  assert.equal(res.status, 200);
  assert.deepEqual(Array.from(res.bytes ?? []), [0x00, 0x41, 0x80, 0xff]);
  assert.equal(res.versionHeader, "7");
});

test("syncXhrRequest reads plain text and handles missing XMLHttpRequest", () => {
  class TextXhr {
    status = 200;
    responseText = '{"ok":true}';
    open() {}
    send() {}
    getResponseHeader() {
      return null;
    }
  }
  const res = syncXhrRequest("/api/x", { xhr: TextXhr });
  assert.equal(res.status, 200);
  assert.equal(res.text, '{"ok":true}');
  assert.equal(res.bytes, null);
  const missing = syncXhrRequest("/api/x", { xhr: null });
  assert.equal(missing.status, 0);
});
