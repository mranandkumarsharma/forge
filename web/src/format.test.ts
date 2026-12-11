import { bytes, compact, duration, home, pct } from "./format";

test("bytes", () => {
  expect(bytes(null)).toBe("?");
  expect(bytes(512)).toBe("512 B");
  expect(bytes(1536)).toBe("1.5 KiB");
  expect(bytes(36 * 1024 ** 3)).toBe("36.0 GiB");
  expect(bytes(926 * 1024 ** 3)).toBe("926 GiB");
});

test("pct keeps unknown distinct from zero", () => {
  expect(pct(null)).toBe("?");
  expect(pct(0)).toBe("0.0%");
});

test("compact and duration", () => {
  expect(compact(1284)).toBe("1,284");
  expect(compact(12900)).toBe("12.9K");
  expect(duration(90e9)).toBe("1m");
  expect(duration(26 * 3600e9)).toBe("1d 2h");
});

test("home redacts only a /Users prefix", () => {
  expect(home("/Users/alex/code/app")).toBe("~/code/app");
  expect(home("/Users/alex")).toBe("~");
  expect(home("/opt/Users/x")).toBe("/opt/Users/x");
});
