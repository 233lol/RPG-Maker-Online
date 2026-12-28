import test from "node:test";
import assert from "node:assert/strict";
import {
  buildLibraryTagOptions,
  filterAndSortGames,
  gameCardTags,
  libraryCompletedCount,
  libraryFavoriteCount,
  libraryPlayedCount,
  recentContinueGames,
  visibleLibraryTagOptions,
} from "../src/library_filter.ts";
import type { GameSummary } from "../src/types.ts";

function game(id: number, patch: Partial<GameSummary> = {}): GameSummary {
  return {
    id,
    key: `g${id}`,
    name: `Game ${id}`,
    engine: "mv",
    title: "",
    version: "",
    description: "",
    tags: "",
    enabled: true,
    has_icon: false,
    favorite: false,
    last_played_at: null,
    play_count: 0,
    save_count: 0,
    save_bytes: 0,
    ...patch,
  };
}

const fixtures: GameSummary[] = [
  game(1, {
    name: "Zeta Quest",
    favorite: true,
    last_played_at: 300,
    save_count: 4,
    playtime_seconds: 100,
    rating_avg: 3.5,
    rating_count: 2,
    tags: "RPG, Action",
    status: "completed",
    developer: "North Studio",
    localized_tags: [
      { key: "rpg", names: { "zh-CN": "角色扮演", "en-US": "RPG" } },
      { key: "action", names: { "zh-CN": "动作", "en-US": "Action" } },
    ],
  }),
  game(2, {
    name: "Alpha Puzzle",
    engine: "mz",
    last_played_at: 500,
    save_count: 1,
    playtime_seconds: 900,
    rating_avg: 4.8,
    rating_count: 1,
    tags: "Puzzle",
    status: "playing",
    localized_tags: [{ key: "puzzle", names: { "zh-CN": "解谜", "en-US": "Puzzle" } }],
  }),
  game(3, {
    name: "Beta Idle",
    enabled: false,
    last_played_at: 900,
    favorite: true,
    save_count: 9,
    rating_avg: 0,
    tags: "RPG",
    localized_tags: [{ key: "rpg", names: { "zh-CN": "角色扮演", "en-US": "RPG" } }],
  }),
];

test("filterAndSortGames filters by favorite, played, search and tags", () => {
  const base = { search: "", filter: "all" as const, sort: "name" as const, selectedTags: [] };
  assert.deepEqual(
    filterAndSortGames(fixtures, base).map((g) => g.name),
    ["Alpha Puzzle", "Beta Idle", "Zeta Quest"]
  );
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, filter: "favorite" }).map((g) => g.name),
    ["Beta Idle", "Zeta Quest"]
  );
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, filter: "played" }).map((g) => g.name),
    ["Alpha Puzzle", "Beta Idle", "Zeta Quest"]
  );
  // Play status filters include "none" for games without a status.
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, status: "completed" }).map((g) => g.name),
    ["Zeta Quest"]
  );
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, status: "playing" }).map((g) => g.name),
    ["Alpha Puzzle"]
  );
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, status: "none" }).map((g) => g.name),
    ["Beta Idle"]
  );
  // Search matches localized tag names and developer metadata case-insensitively.
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, search: "  动作 " }).map((g) => g.name),
    ["Zeta Quest"]
  );
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, search: "north studio" }).map((g) => g.name),
    ["Zeta Quest"]
  );
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, search: "mz" }).map((g) => g.name),
    ["Alpha Puzzle"]
  );
  // Tags use all selected (AND) and accept localized aliases.
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, selectedTags: ["rpg", "动作"] }).map((g) => g.name),
    ["Zeta Quest"]
  );
  assert.deepEqual(
    filterAndSortGames(fixtures, { ...base, selectedTags: ["角色扮演", "puzzle"] }).map((g) => g.name),
    []
  );
});

test("filterAndSortGames applies every sort mode deterministically", () => {
  const base = { search: "", filter: "all" as const, selectedTags: [] };
  const names = (sort: "recent" | "favorite" | "saves" | "rating" | "playtime" | "name") =>
    filterAndSortGames(fixtures, { ...base, sort }).map((g) => g.name);
  assert.deepEqual(names("recent"), ["Beta Idle", "Alpha Puzzle", "Zeta Quest"]);
  assert.deepEqual(names("favorite"), ["Beta Idle", "Zeta Quest", "Alpha Puzzle"]);
  assert.deepEqual(names("saves"), ["Beta Idle", "Zeta Quest", "Alpha Puzzle"]);
  assert.deepEqual(names("rating"), ["Alpha Puzzle", "Zeta Quest", "Beta Idle"]);
  assert.deepEqual(names("playtime"), ["Alpha Puzzle", "Zeta Quest", "Beta Idle"]);
  assert.deepEqual(names("name"), ["Alpha Puzzle", "Beta Idle", "Zeta Quest"]);
});

test("buildLibraryTagOptions groups localized names and counts games once", () => {
  const options = buildLibraryTagOptions(fixtures, "zh");
  assert.deepEqual(
    options.map((o) => [o.key, o.label, o.count]),
    [
      ["rpg", "角色扮演", 2],
      ["action", "动作", 1],
      ["puzzle", "解谜", 1],
    ]
  );
  // Regional/English locale changes only the displayed label.
  const en = buildLibraryTagOptions(fixtures, "en");
  assert.equal(en.find((o) => o.key === "rpg")?.label, "RPG");
  // Games without localized_tags fall back to splitting the legacy tags field.
  const legacy = buildLibraryTagOptions([game(9, { tags: "Horror, Mystery" })], "en");
  assert.deepEqual(
    legacy.map((o) => [o.key, o.count]),
    [
      ["horror", 1],
      ["mystery", 1],
    ]
  );
});

test("visibleLibraryTagOptions collapses extra tags but keeps selected ones", () => {
  const options = Array.from({ length: 15 }, (_, i) => ({
    key: `t${i}`,
    names: {},
    label: `Tag ${i}`,
    count: 15 - i,
  }));
  assert.equal(visibleLibraryTagOptions(options, [], false).length, 12);
  assert.equal(visibleLibraryTagOptions(options, [], true).length, 15);
  const expandedBySelection = visibleLibraryTagOptions(options, ["t14"], false);
  assert.equal(expandedBySelection.length, 13);
  assert.equal(expandedBySelection.at(-1)?.key, "t14");
  assert.equal(visibleLibraryTagOptions(options.slice(0, 5), [], false).length, 5);
});

test("library counters and continue row ignore disabled games", () => {
  assert.equal(libraryFavoriteCount(fixtures), 2);
  assert.equal(libraryPlayedCount(fixtures), 3);
  assert.equal(libraryCompletedCount(fixtures), 1);
  assert.deepEqual(
    recentContinueGames(fixtures).map((g) => g.name),
    ["Alpha Puzzle", "Zeta Quest"]
  );
  assert.deepEqual(
    recentContinueGames(fixtures, 1).map((g) => g.name),
    ["Alpha Puzzle"]
  );
  assert.deepEqual(
    gameCardTags(fixtures[0]).map((t) => t.key),
    ["rpg", "action"]
  );
});
