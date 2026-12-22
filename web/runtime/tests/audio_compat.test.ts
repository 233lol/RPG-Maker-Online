import test from "node:test";
import assert from "node:assert/strict";
import { installAndroidAudioExtensionFix } from "../src/audio_compat.ts";

function makeEnv(userAgent: string) {
  const timeouts: Array<{ fn: () => void; cleared: boolean }> = [];
  const intervals: Array<{ fn: () => void; cleared: boolean }> = [];
  const win: any = {
    navigator: { userAgent },
    setTimeout(fn: () => void) {
      const entry = { fn, cleared: false };
      timeouts.push(entry);
      return entry;
    },
    clearTimeout(entry: any) {
      if (entry) entry.cleared = true;
    },
    setInterval(fn: () => void) {
      const entry = { fn, cleared: false };
      intervals.push(entry);
      return entry;
    },
    clearInterval(entry: any) {
      if (entry) entry.cleared = true;
    },
    addEventListener() {},
  };
  const doc = { addEventListener() {} };
  return { win, doc, timeouts, intervals };
}

test("Android Chrome falls back from missing .m4a to .ogg", () => {
  const { win, doc, timeouts } = makeEnv("Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/126.0 Mobile Safari/537.36");
  installAndroidAudioExtensionFix(win, doc);
  // Engine scripts load after runtime.js.
  win.AudioManager = {
    audioFileExt() {
      return ".m4a";
    },
  };
  timeouts[0].fn();
  assert.equal(win.AudioManager.audioFileExt(), ".ogg");
  assert.equal(win.AudioManager.audioFileExt.__rmoAndroidOgg, true);
});

test("Android plugin overrides are preserved", () => {
  const { win, doc, timeouts, intervals } = makeEnv("Mozilla/5.0 (Linux; Android 14) Chrome/126.0 Mobile");
  installAndroidAudioExtensionFix(win, doc);
  let calls = 0;
  win.AudioManager = {
    audioFileExt() {
      calls++;
      return ".ogg";
    },
  };
  timeouts[0].fn();
  assert.equal(win.AudioManager.audioFileExt(), ".ogg");
  assert.equal(calls, 1);
  assert.equal(intervals[0].cleared, true, "polling stops after patching");
});

test("non-Android browsers and non-m4a extensions are untouched", () => {
  const desktop = makeEnv("Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/126.0");
  installAndroidAudioExtensionFix(desktop.win, desktop.doc);
  desktop.win.AudioManager = {
    audioFileExt() {
      return ".m4a";
    },
  };
  desktop.timeouts.forEach((t) => t.fn());
  assert.equal(desktop.win.AudioManager.audioFileExt(), ".m4a");

  const android = makeEnv("Mozilla/5.0 (Linux; Android 14) Chrome/126.0 Mobile");
  installAndroidAudioExtensionFix(android.win, android.doc);
  android.win.AudioManager = {
    audioFileExt() {
      return ".mp3";
    },
  };
  android.timeouts[0].fn();
  assert.equal(android.win.AudioManager.audioFileExt(), ".mp3");
});
