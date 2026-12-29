import test from "node:test";
import assert from "node:assert/strict";
import { PIXELATED_CSS, PIXELATED_STYLE_ID, applyPixelatedRendering } from "../src/display_opts.ts";

function fakeDocument() {
  const children: any[] = [];
  const doc: any = {
    head: {
      appendChild(el: any) {
        children.push(el);
        return el;
      },
    },
    createElement(tag: string) {
      return {
        tagName: tag.toUpperCase(),
        id: "",
        textContent: "",
        removed: false,
        remove() {
          this.removed = true;
          const idx = children.indexOf(this);
          if (idx >= 0) children.splice(idx, 1);
        },
      };
    },
    getElementById(id: string) {
      return children.find((el) => el.id === id) || null;
    },
  };
  return { doc, children };
}

test("pixelated rendering toggle injects and removes a single style element", () => {
  const { doc, children } = fakeDocument();
  applyPixelatedRendering(doc, true);
  assert.equal(children.length, 1);
  assert.equal(children[0].id, PIXELATED_STYLE_ID);
  assert.equal(children[0].textContent, PIXELATED_CSS);
  applyPixelatedRendering(doc, true);
  assert.equal(children.length, 1);
  applyPixelatedRendering(doc, false);
  assert.equal(children.length, 0);
  applyPixelatedRendering(doc, false);
  assert.equal(children.length, 0);
});
