// Rewrites import.meta and dynamic import() without touching comments/strings.
const isIdentChar = (ch: string | undefined) => !!ch && /[A-Za-z0-9_$]/.test(ch);

// String/comment-aware rewrite of `import.meta` and dynamic `import(` so
// game code and strings that merely mention these tokens stay untouched.
export function rewriteModuleTokens(code: string): string {
  let out = "";
  let i = 0;
  while (i < code.length) {
    const ch = code[i];
    if (ch === "/" && code[i + 1] === "/") {
      const end = code.indexOf("\n", i);
      if (end < 0) {
        out += code.slice(i);
        break;
      }
      out += code.slice(i, end + 1);
      i = end + 1;
      continue;
    }
    if (ch === "/" && code[i + 1] === "*") {
      const end = code.indexOf("*/", i + 2);
      if (end < 0) {
        out += code.slice(i);
        break;
      }
      out += code.slice(i, end + 2);
      i = end + 2;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "`") {
      let j = i + 1;
      while (j < code.length) {
        if (code[j] === "\\") {
          j += 2;
          continue;
        }
        if (code[j] === ch) break;
        j++;
      }
      out += code.slice(i, Math.min(j + 1, code.length));
      i = j + 1;
      continue;
    }
    if (code.startsWith("import", i) && !isIdentChar(code[i - 1]) && !isIdentChar(code[i + 6])) {
      if (code.startsWith(".meta", i + 6) && !isIdentChar(code[i + 11])) {
        out += "__rmoMeta";
        i += 11;
        continue;
      }
      let j = i + 6;
      while (j < code.length && /\s/.test(code[j])) j++;
      if (code[j] === "(") {
        out += "__rmoImport";
        i += 6;
        continue;
      }
    }
    out += ch;
    i++;
  }
  return out;
}

export function lazyStub(moduleName: string): any {
  const fn: any = function () {
    return lazyStub(moduleName);
  };
  return new Proxy(fn, {
    get(target, prop) {
      if (prop === "then") return undefined;
      if (prop === Symbol.toPrimitive) return () => 0;
      if (prop === Symbol.iterator) return undefined;
      if (prop === "toJSON") return () => ({});
      if (prop === "prototype") return target.prototype;
      return lazyStub(moduleName);
    },
    apply() {
      return lazyStub(moduleName);
    },
    construct() {
      return {};
    },
  });
}
