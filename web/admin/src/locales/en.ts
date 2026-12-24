// English translations are split by domain under ./en/ and merged here.
// Keys are Chinese source strings; missing entries fall back to Chinese.
import { enCore } from "./en/core.ts";
import { enAdmin } from "./en/admin.ts";
import { enSaves } from "./en/saves.ts";
import { enExtra } from "./en/extra.ts";

export { enCore, enAdmin, enSaves, enExtra };

export const en: Record<string, string> = {
  ...enCore,
  ...enAdmin,
  ...enSaves,
  ...enExtra,
};
