import { act, renderHook } from "@testing-library/react";
import { setToken } from "./api";
import { usePoll } from "./hooks";

let hidden = false;
const setHidden = (v: boolean) => {
  hidden = v;
  document.dispatchEvent(new Event("visibilitychange"));
};

beforeEach(() => {
  vi.restoreAllMocks();
  vi.useFakeTimers();
  hidden = false;
  vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
  setToken("a".repeat(64));
});
afterEach(() => vi.useRealTimers());

// slowServer answers after 500 ms and counts requests.
function slowServer() {
  return vi.spyOn(globalThis, "fetch").mockImplementation(
    () => new Promise((ok) => setTimeout(() => ok(new Response(JSON.stringify({ schema_version: 1, command: "x", data: 1 }))), 500)),
  );
}

test("coming back to the page during a request does not start a second loop", async () => {
  const fetches = slowServer();
  const { unmount } = renderHook(() => usePoll("x", 2000));
  await act(() => vi.advanceTimersByTimeAsync(2600)); // the second request is on its way
  expect(fetches).toHaveBeenCalledTimes(2);
  await act(async () => {
    setHidden(true);
    setHidden(false);
  });
  const before = fetches.mock.calls.length;
  await act(() => vi.advanceTimersByTimeAsync(25_000)); // one loop: every 2.5 s
  expect(fetches.mock.calls.length - before).toBeLessThanOrEqual(10);
  unmount();
});

test("a hidden page waits instead of spinning, and loads when shown", async () => {
  const fetches = slowServer();
  hidden = true;
  const timers = vi.spyOn(globalThis, "setTimeout");
  const { result, unmount } = renderHook(() => usePoll("x", 0));
  await act(() => vi.advanceTimersByTimeAsync(50));
  expect(fetches).not.toHaveBeenCalled();
  expect(timers.mock.calls.length).toBeLessThan(5);
  await act(async () => setHidden(false));
  await act(() => vi.advanceTimersByTimeAsync(600));
  expect(fetches).toHaveBeenCalledTimes(1);
  expect(result.current.data).toBe(1);
  unmount();
});
