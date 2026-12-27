import test from "node:test";
import assert from "node:assert/strict";
import { userImportPreview } from "../src/user_import.ts";

test("userImportPreview skips header, comments and blank lines", () => {
  const text = [
    "username,password,role,quota_mb",
    "# a comment",
    "",
    "alice,secret,user,512",
    "  bob ,secret2,ADMIN,0 ",
    "carol,secret3",
    ",ignored,admin,0",
  ].join("\r\n");
  assert.deepEqual(userImportPreview(text), {
    names: ["alice", "bob", "carol"],
    admins: ["bob"],
  });
});

test("userImportPreview tolerates data without a header row", () => {
  assert.deepEqual(userImportPreview("dave,pw,admin\nerin,pw"), {
    names: ["dave", "erin"],
    admins: ["dave"],
  });
  assert.deepEqual(userImportPreview("   \n# only comments\n"), { names: [], admins: [] });
});
