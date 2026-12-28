import test from "node:test";
import assert from "node:assert/strict";
import {
  libraryStateFromQuery,
  parseLibraryFilter,
  parseLibrarySort,
  parseLibraryStatus,
  queryFromLibraryState,
  sameLibraryQuery,
} from "../src/library_query.ts";

test("libraryStateFromQuery uses defaults and validates filter/sort", () => {
  assert.deepEqual(libraryStateFromQuery({}), { search: "", filter: "all", status: "", sort: "recent", tag: "" });
  assert.deepEqual(libraryStateFromQuery({ q: "hero", filter: "favorite", status: "completed", sort: "rating", tag: "RPG" }), {
    search: "hero",
    filter: "favorite",
    status: "completed",
    sort: "rating",
    tag: "RPG",
  });
  assert.deepEqual(libraryStateFromQuery({ filter: "bogus", status: "bogus", sort: "unknown", q: ["first", "second"], tag: "x" }), {
    search: "first",
    filter: "all",
    status: "",
    sort: "recent",
    tag: "x",
  });
  assert.equal(parseLibraryFilter("played"), "played");
  assert.equal(parseLibraryStatus("completed"), "completed");
  assert.equal(parseLibraryStatus("bogus"), "");
  assert.equal(parseLibrarySort("playtime"), "playtime");
});

test("queryFromLibraryState preserves unrelated params and strips defaults", () => {
  const state = libraryStateFromQuery({ q: "hero", filter: "favorite", status: "completed", sort: "rating", tag: "RPG", keep: "yes" });
  assert.deepEqual(queryFromLibraryState({ keep: "yes", filter: "played", q: "old", page: "2" }, state), {
    keep: "yes",
    page: "2",
    q: "hero",
    filter: "favorite",
    status: "completed",
    sort: "rating",
    tag: "RPG",
  });

  assert.deepEqual(
    queryFromLibraryState(
      { keep: "yes", q: "old", filter: "favorite", status: "want", sort: "name", tag: "RPG" },
      libraryStateFromQuery({})
    ),
    { keep: "yes" }
  );
});

test("sameLibraryQuery ignores key order and empty values", () => {
  assert.equal(sameLibraryQuery({ q: "hero", filter: "played" }, { filter: "played", q: "hero" }), true);
  assert.equal(sameLibraryQuery({ q: "hero", filter: "" }, { q: "hero" }), true);
  assert.equal(sameLibraryQuery({ q: "hero" }, { q: "villain" }), false);
  assert.equal(sameLibraryQuery({ q: "hero" }, { q: "hero", sort: "name" }), false);
});
