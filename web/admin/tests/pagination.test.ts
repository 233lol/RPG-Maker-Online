import test from "node:test";
import assert from "node:assert/strict";
import { nextTick, ref } from "vue";
import { usePagination } from "../src/pagination.ts";

test("usePagination slices rows across pages and updates page count", () => {
  const source = ref(Array.from({ length: 55 }, (_, i) => i + 1));
  const { page, pageSize, total, pageCount, paged } = usePagination(source);

  assert.equal(pageSize.value, 50);
  assert.equal(total.value, 55);
  assert.equal(pageCount.value, 2);
  assert.equal(paged.value.length, 50);
  assert.equal(paged.value[0], 1);
  assert.equal(paged.value[49], 50);

  page.value = 2;
  assert.deepEqual(paged.value, [51, 52, 53, 54, 55]);

  pageSize.value = 20;
  assert.equal(pageCount.value, 3);
  assert.deepEqual(paged.value, [21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40]);
});

test("usePagination clamps the page when page size grows", async () => {
  const source = ref(Array.from({ length: 55 }, (_, i) => i + 1));
  const { page, pageSize, pageCount, paged } = usePagination(source, 10);
  page.value = 6;
  assert.deepEqual(paged.value, [51, 52, 53, 54, 55]);

  pageSize.value = 20;
  await nextTick();
  assert.equal(pageCount.value, 3);
  assert.equal(page.value, 3);
  assert.equal(paged.value.length, 15);
  assert.equal(paged.value[0], 41);
  assert.equal(paged.value[14], 55);
});

test("usePagination clamps the page when rows shrink or clear", async () => {
  const source = ref(Array.from({ length: 30 }, (_, i) => i + 1));
  const { page, pageCount, paged } = usePagination(source, 10);
  page.value = 3;
  assert.deepEqual(paged.value, [21, 22, 23, 24, 25, 26, 27, 28, 29, 30]);

  source.value = source.value.slice(0, 12);
  await nextTick();
  assert.equal(pageCount.value, 2);
  assert.equal(page.value, 2);
  assert.deepEqual(paged.value, [11, 12]);

  source.value = [];
  await nextTick();
  assert.equal(pageCount.value, 1);
  assert.equal(page.value, 1);
  assert.deepEqual(paged.value, []);

  source.value = [7, 8];
  await nextTick();
  assert.equal(pageCount.value, 1);
  assert.deepEqual(paged.value, [7, 8]);
});

test("usePagination handles custom initial page size", () => {
  const source = ref(["a", "b", "c"]);
  const { page, pageSize, total, pageCount, paged } = usePagination(source, 2);
  assert.equal(pageSize.value, 2);
  assert.equal(total.value, 3);
  assert.equal(pageCount.value, 2);
  assert.deepEqual(paged.value, ["a", "b"]);
  page.value = 2;
  assert.deepEqual(paged.value, ["c"]);
});
