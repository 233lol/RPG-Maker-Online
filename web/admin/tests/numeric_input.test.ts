import test from "node:test";
import assert from "node:assert/strict";
import { numberInputValue } from "../src/numeric_input.ts";

test("numberInputValue rejects cleared, blank and non-finite inputs", () => {
  assert.equal(numberInputValue(null), null);
  assert.equal(numberInputValue(undefined), null);
  assert.equal(numberInputValue(""), null);
  assert.equal(numberInputValue("   "), null);
  assert.equal(numberInputValue(Number.NaN), null);
  assert.equal(numberInputValue(Number.POSITIVE_INFINITY), null);
  assert.equal(numberInputValue("abc"), null);
  assert.equal(numberInputValue({}), null);
  assert.equal(numberInputValue(true), null);
});

test("numberInputValue preserves explicit zero and parses numeric strings", () => {
  assert.equal(numberInputValue(0), 0);
  assert.equal(numberInputValue("0"), 0);
  assert.equal(numberInputValue(64), 64);
  assert.equal(numberInputValue(" 64.5 "), 64.5);
  assert.equal(numberInputValue(-5), -5);
});
