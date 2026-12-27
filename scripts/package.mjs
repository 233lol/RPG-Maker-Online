import { spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import zlib from "node:zlib";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const defaultTargets = "linux/amd64/v3,windows/amd64/v3";
const bundleFiles = ["README.md", "LICENSE", "rmo.example.toml", "node.example.toml"];

function usage() {
  console.log(`Usage: pnpm run package -- [options]

Options:
  --targets <list>   Comma separated os/arch[/goamd64] targets
                     (default: ${defaultTargets})
  --output <dir>     Output directory (default: dist, env RMO_OUT_DIR)
  --skip-check       Skip pnpm run check
  --with-tests       Run go test ./... -count=1 (tests are skipped by default)
  -h, --help         Show this help

Environment:
  RMO_VERSION, RMO_COMMIT, RMO_BUILD_TIME override build metadata.
  RMO_TARGETS sets the default target list.`);
}

function parseArgs(argv) {
  const opts = {
    skipCheck: false,
    withTests: false,
    targets: process.env.RMO_TARGETS || defaultTargets,
    output: process.env.RMO_OUT_DIR || "dist",
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "-h" || arg === "--help") {
      usage();
      process.exit(0);
    } else if (arg === "--skip-check") {
      opts.skipCheck = true;
    } else if (arg === "--with-tests") {
      opts.withTests = true;
    } else if (arg === "--skip-tests") {
      opts.withTests = false;
    } else if (arg === "--targets" || arg.startsWith("--targets=")) {
      opts.targets = arg.includes("=") ? arg.slice(arg.indexOf("=") + 1) : argv[++i];
    } else if (arg === "--output" || arg.startsWith("--output=")) {
      opts.output = arg.includes("=") ? arg.slice(arg.indexOf("=") + 1) : argv[++i];
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  if (!opts.targets) throw new Error("Missing target list");
  if (!opts.output) throw new Error("Missing output directory");
  return opts;
}

function run(cmd, args, options = {}) {
  const { shellOnWindows, ...spawnOptions } = options;
  const useShell = process.platform === "win32" && shellOnWindows === true;
  const result = useShell
    ? spawnSync(`${cmd} ${args.join(" ")}`, { cwd: root, stdio: "inherit", shell: true, ...spawnOptions })
    : spawnSync(cmd, args, { cwd: root, stdio: "inherit", ...spawnOptions });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    throw new Error(`${cmd} ${args.join(" ")} failed with exit code ${result.status}`);
  }
}

function capture(cmd, args) {
  const result = spawnSync(cmd, args, { cwd: root, encoding: "utf8" });
  if (result.status !== 0) return "";
  return (result.stdout || "").trim();
}

function parseTargets(value) {
  const targets = value
    .split(",")
    .map((part) => part.trim())
    .filter(Boolean)
    .map((part) => {
      const [osName, arch, variant = ""] = part.split("/");
      if (!osName || !arch) throw new Error(`Invalid target: ${part}`);
      if (variant && arch !== "amd64") throw new Error(`GOAMD64 variant is only valid for amd64: ${part}`);
      return { os: osName, arch, variant };
    });
  if (targets.length === 0) throw new Error("No targets specified");
  return targets;
}

function buildMetadata() {
  let version = process.env.RMO_VERSION || "";
  if (!version) version = capture("git", ["describe", "--tags", "--always", "--dirty"]) || "dev";
  version = version.replace(/^v/, "");
  let commit = process.env.RMO_COMMIT || "";
  if (!commit) commit = capture("git", ["rev-parse", "--short=12", "HEAD"]) || "unknown";
  let buildTime = process.env.RMO_BUILD_TIME || "";
  if (!buildTime) buildTime = new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
  return { version, commit, buildTime };
}

function targetLabel(target) {
  return `${target.arch}${target.variant ? `_${target.variant}` : ""}`;
}

function archiveName(version, target) {
  const ext = target.os === "windows" ? "zip" : "tar.gz";
  return `rmo_${version}_${target.os}_${targetLabel(target)}.${ext}`;
}

function writeTarField(header, offset, length, value) {
  header.write(String(value).slice(0, length), offset, length, "ascii");
}

function octal(value, width) {
  return `${Math.max(0, Math.floor(value)).toString(8).padStart(width - 1, "0")}\0`;
}

function createTar(entries, mtimeSeconds) {
  const chunks = [];
  for (const entry of entries) {
    const data = entry.data;
    const header = Buffer.alloc(512, 0);
    writeTarField(header, 0, 100, entry.name);
    writeTarField(header, 100, 8, octal(entry.mode, 8));
    writeTarField(header, 108, 8, octal(0, 8));
    writeTarField(header, 116, 8, octal(0, 8));
    writeTarField(header, 124, 12, octal(data.length, 12));
    writeTarField(header, 136, 12, octal(mtimeSeconds, 12));
    header.fill(0x20, 148, 156);
    writeTarField(header, 156, 1, "0");
    writeTarField(header, 257, 6, "ustar\0");
    writeTarField(header, 263, 2, "00");
    writeTarField(header, 265, 32, "");
    writeTarField(header, 297, 32, "");
    writeTarField(header, 329, 8, octal(0, 8));
    writeTarField(header, 337, 8, octal(0, 8));
    writeTarField(header, 345, 155, "");
    let checksum = 0;
    for (const byte of header) checksum += byte;
    writeTarField(header, 148, 8, `${checksum.toString(8).padStart(6, "0")}\0 `);
    chunks.push(header, data);
    const padding = (512 - (data.length % 512)) % 512;
    if (padding > 0) chunks.push(Buffer.alloc(padding, 0));
  }
  chunks.push(Buffer.alloc(1024, 0));
  return zlib.gzipSync(Buffer.concat(chunks), { level: 9 });
}

const crcTable = (() => {
  const table = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    table[i] = c >>> 0;
  }
  return table;
})();

function crc32(buffer) {
  let crc = 0xffffffff;
  for (const byte of buffer) crc = crcTable[(crc ^ byte) & 0xff] ^ (crc >>> 8);
  return (crc ^ 0xffffffff) >>> 0;
}

function dosDateTime(date) {
  const year = Math.max(1980, date.getFullYear());
  const dosTime = (date.getHours() << 11) | (date.getMinutes() << 5) | (date.getSeconds() >> 1);
  const dosDate = ((year - 1980) << 9) | ((date.getMonth() + 1) << 5) | date.getDate();
  return { dosTime, dosDate };
}

function createZip(entries, mtime) {
  const { dosTime, dosDate } = dosDateTime(mtime);
  const localParts = [];
  const centralParts = [];
  let offset = 0;
  for (const entry of entries) {
    const name = Buffer.from(entry.name, "utf8");
    const data = entry.data;
    const crc = crc32(data);
    const compressed = zlib.deflateRawSync(data, { level: 9 });
    const useDeflate = compressed.length < data.length;
    const method = useDeflate ? 8 : 0;
    const body = useDeflate ? compressed : data;
    const flags = 0x0800;

    const local = Buffer.alloc(30, 0);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt16LE(flags, 6);
    local.writeUInt16LE(method, 8);
    local.writeUInt16LE(dosTime, 10);
    local.writeUInt16LE(dosDate, 12);
    local.writeUInt32LE(crc, 14);
    local.writeUInt32LE(body.length, 18);
    local.writeUInt32LE(data.length, 22);
    local.writeUInt16LE(name.length, 26);
    local.writeUInt16LE(0, 28);
    localParts.push(local, name, body);

    const central = Buffer.alloc(46, 0);
    central.writeUInt32LE(0x02014b50, 0);
    central.writeUInt16LE((3 << 8) | 20, 4);
    central.writeUInt16LE(20, 6);
    central.writeUInt16LE(flags, 8);
    central.writeUInt16LE(method, 10);
    central.writeUInt16LE(dosTime, 12);
    central.writeUInt16LE(dosDate, 14);
    central.writeUInt32LE(crc, 16);
    central.writeUInt32LE(body.length, 20);
    central.writeUInt32LE(data.length, 24);
    central.writeUInt16LE(name.length, 28);
    central.writeUInt16LE(0, 30);
    central.writeUInt16LE(0, 32);
    central.writeUInt16LE(0, 34);
    central.writeUInt16LE(0, 36);
    central.writeUInt32LE(((0o100000 | entry.mode) << 16) >>> 0, 38);
    central.writeUInt32LE(offset, 42);
    centralParts.push(central, name);

    offset += local.length + name.length + body.length;
  }
  const central = Buffer.concat(centralParts);
  const eocd = Buffer.alloc(22, 0);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(0, 4);
  eocd.writeUInt16LE(0, 6);
  eocd.writeUInt16LE(entries.length, 8);
  eocd.writeUInt16LE(entries.length, 10);
  eocd.writeUInt32LE(central.length, 12);
  eocd.writeUInt32LE(offset, 16);
  eocd.writeUInt16LE(0, 20);
  return Buffer.concat([...localParts, central, eocd]);
}

function sha256(data) {
  return crypto.createHash("sha256").update(data).digest("hex");
}

function writeArtifact(dest, data) {
  try {
    fs.writeFileSync(dest, data);
  } catch (err) {
    if (err?.code !== "EBUSY" && err?.code !== "EPERM" && err?.code !== "EACCES") throw err;
    const tmp = `${dest}.tmp-${process.pid}`;
    fs.writeFileSync(tmp, data);
    try {
      fs.copyFileSync(tmp, dest);
    } finally {
      fs.rmSync(tmp, { force: true });
    }
  }
}

function main() {
  const opts = parseArgs(process.argv.slice(2));
  const targets = parseTargets(opts.targets);
  const { version, commit, buildTime } = buildMetadata();
  const outDir = path.resolve(root, opts.output);
  fs.mkdirSync(outDir, { recursive: true });

  console.log(`Packaging rmo ${version} (${commit}) at ${buildTime}`);
  if (!opts.skipCheck) run("pnpm", ["run", "check"], { shellOnWindows: true });
  if (opts.withTests) run("go", ["test", "./...", "-count=1"]);

  const ldflags = `-s -w -X rpgmaker-online/internal/app.Version=${version} -X rpgmaker-online/internal/app.Commit=${commit} -X rpgmaker-online/internal/app.BuildTime=${buildTime}`;
  const mtime = new Date(buildTime);
  const mtimeSeconds = Number.isNaN(mtime.getTime()) ? Math.floor(Date.now() / 1000) : Math.floor(mtime.getTime() / 1000);
  for (const target of targets) {
    const stage = fs.mkdtempSync(path.join(os.tmpdir(), "rmo-package-"));
    try {
      const binaryName = target.os === "windows" ? "rmo.exe" : "rmo";
      const binaryPath = path.join(stage, binaryName);
      const env = { ...process.env, CGO_ENABLED: "0", GOOS: target.os, GOARCH: target.arch };
      if (target.arch === "amd64" && target.variant) env.GOAMD64 = target.variant;
      else delete env.GOAMD64;
      run("go", ["build", "-trimpath", "-ldflags", ldflags, "-o", binaryPath, "."], { env });

      const entries = [
        { name: binaryName, data: fs.readFileSync(binaryPath), mode: 0o755 },
        ...bundleFiles
          .filter((name) => fs.existsSync(path.join(root, name)))
          .map((name) => ({ name, data: fs.readFileSync(path.join(root, name)), mode: 0o644 })),
      ];
      const archive = archiveName(version, target);
      const data = target.os === "windows" ? createZip(entries, mtime) : createTar(entries, mtimeSeconds);
      const dest = path.join(outDir, archive);
      writeArtifact(dest, data);
      console.log(`Created ${path.relative(root, dest)} (${(data.length / 1024 / 1024).toFixed(2)} MiB)`);
    } finally {
      fs.rmSync(stage, { recursive: true, force: true });
    }
  }

  const artifacts = fs
    .readdirSync(outDir)
    .filter((name) => name.startsWith("rmo_") && /\.(tar\.gz|zip)$/.test(name))
    .sort();
  const checksumLines = artifacts.map((name) => `${sha256(fs.readFileSync(path.join(outDir, name)))}  ${name}`);
  fs.writeFileSync(path.join(outDir, "checksums.txt"), `${checksumLines.join("\n")}\n`, "ascii");
  console.log(`Updated ${path.relative(root, path.join(outDir, "checksums.txt"))}`);
  for (const line of checksumLines) console.log(`  ${line}`);
}

main();
