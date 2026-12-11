import { ApiError, getDoc, setToken, takeToken } from "./api";

const TOKEN = "a".repeat(64);

function fakeLocation(hash: string): Location {
  return { hash, pathname: "/", search: "" } as Location;
}

beforeEach(() => {
  sessionStorage.clear();
  vi.restoreAllMocks();
});

test("takeToken moves the fragment token to session storage and clears the URL", () => {
  const replace = vi.spyOn(window.history, "replaceState");
  expect(takeToken(fakeLocation(`#token=${TOKEN}`))).toBe(TOKEN);
  expect(sessionStorage.getItem("forge.token")).toBe(TOKEN);
  expect(replace).toHaveBeenCalled();
  // Later loads without a fragment reuse the stored token.
  expect(takeToken(fakeLocation(""))).toBe(TOKEN);
});

test("takeToken rejects malformed tokens", () => {
  expect(takeToken(fakeLocation("#token=<script>"))).toBeNull();
  expect(takeToken(fakeLocation(`#token=${TOKEN}x`))).toBeNull();
});

test("getDoc sends the token header and unwraps the envelope", async () => {
  setToken(TOKEN);
  const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
    new Response(JSON.stringify({ schema_version: 1, command: "status", data: { version: "v1" } }), { status: 200 }),
  );
  await expect(getDoc<{ version: string }>("status")).resolves.toEqual({ version: "v1" });
  const init = fetchMock.mock.calls[0]![1]!;
  expect((init.headers as Record<string, string>)["X-Forge-Token"]).toBe(TOKEN);
  expect(fetchMock.mock.calls[0]![0]).toBe("/api/v1/status");
});

test("getDoc explains an expired session and an unreachable server", async () => {
  setToken(TOKEN);
  vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(new Response(JSON.stringify({ error: "missing" }), { status: 401 }));
  await expect(getDoc("health")).rejects.toThrow(/session has expired/);
  vi.spyOn(globalThis, "fetch").mockRejectedValueOnce(new TypeError("network"));
  await expect(getDoc("health")).rejects.toThrow(/not reachable/);
});

test("getDoc refuses unknown schema versions", async () => {
  setToken(TOKEN);
  vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(JSON.stringify({ schema_version: 2, command: "x", data: {} })));
  await expect(getDoc("x")).rejects.toBeInstanceOf(ApiError);
});

test("getDoc without a token never calls the server", async () => {
  setToken(null);
  const fetchMock = vi.spyOn(globalThis, "fetch");
  await expect(getDoc("health")).rejects.toThrow(/No session token/);
  expect(fetchMock).not.toHaveBeenCalled();
});
