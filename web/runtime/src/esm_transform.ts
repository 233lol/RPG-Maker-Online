import { rewriteModuleTokens } from "./nw_module_rewrite";

// Minimal ESM-to-CommonJS rewrite for simple local modules. Used by both the
// main-thread module loader and the parallel worker loader.
export function hasEsmSyntax(code: string): boolean {
  return /^\s*(?:import|export)\s/m.test(code) || /\bimport\s*\(/.test(code) || /\bimport\.meta\b/.test(code);
}

export function transformEsmToCommonJs(code: string): string {
  if (!hasEsmSyntax(code)) return code;
  const parseExportList = (names: string) => {
    const out: { local: string; remote: string }[] = [];
    const cleaned = names.replace(/\/\*[\s\S]*?\*\//g, " ").replace(/\/\/[^\n]*/g, " ");
    for (const part of cleaned.split(",")) {
      const p = part.trim();
      if (!p) continue;
      const m = /^([A-Za-z_$][\w$]*)\s+as\s+([A-Za-z_$][\w$]*)$/.exec(p);
      if (m) out.push({ local: m[1], remote: m[2] });
      else if (/^[A-Za-z_$][\w$]*$/.test(p)) out.push({ local: p, remote: p });
    }
    return out;
  };
  const exportedNames: string[] = [];
  let reexportSeq = 0;
  let importSeq = 0;
  code = rewriteModuleTokens(code);
  code = code.replace(/^\s*import\s+([^;]+?)\s+from\s+["']([^"']+)["'];?/gm, (_m, clause: string, spec: string) => {
    const c = clause.trim();
    if (c.startsWith("* as ")) return `const ${c.slice(5).trim()} = require(${JSON.stringify(spec)});`;
    if (c.startsWith("{")) {
      const inner = c.slice(1, -1).replace(/\s+as\s+/g, ": ");
      return `const { ${inner} } = require(${JSON.stringify(spec)});`;
    }
    const parts = c
      .split(",")
      .map((x) => x.trim())
      .filter(Boolean);
    const def = parts[0];
    const rest = parts.slice(1);
    const tmp = `__rmo_esm_${++importSeq}`;
    let out = `const ${tmp} = require(${JSON.stringify(spec)}); const ${def} = ${tmp} && ${tmp}.default !== undefined ? ${tmp}.default : ${tmp};`;
    for (const p of rest) {
      if (p.startsWith("{")) {
        const inner = p.slice(1, -1).replace(/\s+as\s+/g, ": ");
        out += ` const { ${inner} } = ${tmp};`;
      } else if (p.startsWith("* as ")) {
        out += ` const ${p.slice(5).trim()} = ${tmp};`;
      }
    }
    return out;
  });
  code = code.replace(/^\s*import\s+["']([^"']+)["'];?/gm, (_m, spec: string) => `require(${JSON.stringify(spec)});`);
  code = code.replace(
    /^(\s*)export\s+\*\s+as\s+([A-Za-z_$][\w$]*)\s+from\s+["']([^"']+)["'];?/gm,
    (_m, _indent: string, ns: string, spec: string) => `exports[${JSON.stringify(ns)}] = require(${JSON.stringify(spec)});`
  );
  code = code.replace(/^(\s*)export\s*\{([^}]*)\}\s*from\s*["']([^"']+)["'];?/gm, (_m, _indent: string, names: string, spec: string) => {
    const tmp = `__rmo_reexport_${++reexportSeq}`;
    const lines = [`const ${tmp} = require(${JSON.stringify(spec)});`];
    for (const p of parseExportList(names)) {
      lines.push(`exports[${JSON.stringify(p.remote)}] = ${tmp}[${JSON.stringify(p.local)}];`);
    }
    return lines.join(" ");
  });
  code = code.replace(/^\s*export\s+default\s+/gm, "module.exports.default = ");
  code = code.replace(/^\s*export\s*\{([^}]*)\};?/gm, (_m, names: string) => {
    for (const p of parseExportList(names)) exportedNames.push(`${p.remote}:${p.local}`);
    return "";
  });
  code = code.replace(
    /^(\s*)export\s+(async\s+function|function|class|const|let|var)\s+([A-Za-z_$][\w$]*)/gm,
    (_m, indent: string, kind: string, name: string) => {
      exportedNames.push(`${name}:${name}`);
      return `${indent}${kind} ${name}`;
    }
  );
  code = code.replace(
    /^(\s*)export\s+\*\s+from\s+["']([^"']+)["'];?/gm,
    (_m, _indent: string, spec: string) => `Object.assign(exports, require(${JSON.stringify(spec)}));`
  );
  if (exportedNames.length) {
    code +=
      "\n" +
      exportedNames
        .map((e) => {
          const sep = e.indexOf(":");
          const remote = sep >= 0 ? e.slice(0, sep) : e;
          const local = sep >= 0 ? e.slice(sep + 1) : e;
          return remote === local ? `exports.${local} = ${local};` : `exports[${JSON.stringify(remote)}] = ${local};`;
        })
        .join("\n");
  }
  return code;
}
