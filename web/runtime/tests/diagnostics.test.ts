import test from "node:test";
import assert from "node:assert/strict";
import { DiagnosticsReporter, formatRuntimeDiagnostics, FpsMeter, formatConsoleArgs, installConsoleCapture } from "../src/diagnostics.ts";

test("DiagnosticsReporter dedupes, batches and retries failed flushes", async () => {
  const calls: any[] = [];
  let failNext = false;
  const reporter = new DiagnosticsReporter("/_rmo/api", {
    maxUnique: 3,
    batchSize: 2,
    flushMs: 10,
    fetchImpl: (async (url: string, init: any) => {
      calls.push({ url, body: JSON.parse(init.body) });
      if (failNext) {
        failNext = false;
        return { ok: false, status: 500 };
      }
      return { ok: true, status: 200 };
    }) as any,
  });
  reporter.report("warn", "a");
  reporter.report("warn", "a");
  assert.equal(reporter.pendingCount(), 1);
  reporter.report("error", "b");
  await new Promise((r) => setTimeout(r, 5));
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].body.events, [
    { level: "warn", message: "a" },
    { level: "error", message: "b" },
  ]);
  failNext = true;
  reporter.report("info", "c");
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(calls.length, 2);
  assert.equal(reporter.pendingCount(), 1);
  await reporter.flush();
  assert.equal(calls.length, 3);
  assert.deepEqual(calls[2].body.events, [{ level: "info", message: "c" }]);
  // Unique cap reached; further messages are dropped.
  reporter.report("warn", "dropped");
  assert.equal(reporter.pendingCount(), 0);
  reporter.reset();
});

test("DiagnosticsReporter flushes with beacon payload", () => {
  const beaconCalls: any[] = [];
  const reporter = new DiagnosticsReporter("/_rmo/api", {
    beacon: (url: string, data: any) => {
      beaconCalls.push({ url, data });
      return true;
    },
  });
  reporter.report("error", "boom");
  assert.equal(reporter.flushBeacon(), true);
  assert.equal(beaconCalls.length, 1);
  assert.equal(beaconCalls[0].url, "/_rmo/api/events");
  const parsed = JSON.parse(beaconCalls[0].data);
  assert.deepEqual(parsed.events, [{ level: "error", message: "boom" }]);
  assert.equal(reporter.pendingCount(), 0);
});

test("console capture forwards error/warn while skipping [RMO] warnings", () => {
  const reporter = new DiagnosticsReporter("/_rmo/api", {
    fetchImpl: (async () => ({ ok: true, status: 200 })) as any,
  });
  const logs: any[] = [];
  const fakeConsole: any = {
    error: (...args: any[]) => logs.push(["error", ...args]),
    warn: (...args: any[]) => logs.push(["warn", ...args]),
  };
  const restore = installConsoleCapture(reporter, fakeConsole);
  fakeConsole.error("bad", { x: 1 });
  fakeConsole.warn("[RMO] internal");
  fakeConsole.warn("careful", new Error("oops"));
  assert.equal(logs.length, 3);
  assert.equal(reporter.pendingCount(), 2);
  restore();
  assert.equal(formatConsoleArgs(["x", 1]), "x 1");
});

test("console capture caches repeated identical argument lists", () => {
  const reporter = new DiagnosticsReporter("/_rmo/api", {
    fetchImpl: (async () => ({ ok: true, status: 200 })) as any,
  });
  const fakeConsole: any = {
    error: () => {},
    warn: () => {},
  };
  const restore = installConsoleCapture(reporter, fakeConsole);
  let toJSONCalls = 0;
  const obj = {
    toJSON() {
      toJSONCalls++;
      return { value: 1 };
    },
  };
  fakeConsole.error(obj);
  fakeConsole.error(obj);
  assert.equal(toJSONCalls, 1);
  assert.equal(reporter.pendingCount(), 1);
  fakeConsole.warn("careful", obj);
  fakeConsole.warn("careful", obj);
  assert.equal(toJSONCalls, 2);
  assert.equal(reporter.pendingCount(), 2);
  restore();
});

test("FpsMeter computes frames per second", () => {
  const meter = new FpsMeter();
  meter.tick(1000);
  for (let i = 1; i <= 60; i++) meter.tick(1000 + i * (1000 / 60));
  assert.equal(meter.value, 60);
  meter.tick(2500);
  assert.equal(meter.value, 60);
  meter.reset();
  assert.equal(meter.value, 0);
});

test("formatRuntimeDiagnostics combines metrics and environment", () => {
  const text = formatRuntimeDiagnostics(
    { version: "1.2.3", bootMs: 12, fps: 60, syncState: "synced" },
    { userAgent: "UA", language: "zh", deviceMemory: 4, hardwareConcurrency: 8, screen: "1920x1080" }
  );
  const parsed = JSON.parse(text);
  assert.equal(parsed.runtimeVersion, "1.2.3");
  assert.equal(parsed.fps, 60);
  assert.equal(parsed.environment.userAgent, "UA");
  assert.equal(parsed.environment.deviceMemory, 4);
  assert.equal(parsed.environment.screen, "1920x1080");
});

test("DiagnosticsReporter restores events when beacon fails and avoids oversized keepalive", async () => {
  const reporter = new DiagnosticsReporter("/_rmo/api", {
    beacon: () => false,
  });
  reporter.report("error", "kept");
  assert.equal(reporter.flushBeacon(), false);
  assert.equal(reporter.pendingCount(), 1);
  const okReporter = new DiagnosticsReporter("/_rmo/api", { beacon: () => true });
  okReporter.report("error", "sent");
  assert.equal(okReporter.flushBeacon(), true);
  assert.equal(okReporter.pendingCount(), 0);

  const seen: any[] = [];
  const big = new DiagnosticsReporter("/_rmo/api", {
    maxUnique: 200,
    maxQueue: 200,
    batchSize: 200,
    fetchImpl: (async (_url: string, init: any) => {
      seen.push(init);
      return { ok: true, status: 200 };
    }) as any,
  });
  for (let i = 0; i < 120; i++) big.report("warn", "x".repeat(1000) + i);
  await big.flush();
  assert.equal(seen.length >= 1, true);
  if (seen.length) assert.equal(seen[0].keepalive, undefined);
});
