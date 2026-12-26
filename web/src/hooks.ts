import { useEffect, useRef, useState } from "react";
import { getDoc } from "./api";

export interface Poll<T> {
  data: T | null;
  error: Error | null;
  // stale is true while a refresh is in flight and old data is shown.
  stale: boolean;
}

// usePoll fetches path now and every intervalMs while the page is visible.
// Old data stays on screen during refreshes (no flash, no layout jump).
// Changing refreshKey refetches immediately (e.g. after an action).
export function usePoll<T>(path: string | null, intervalMs: number, refreshKey = 0): Poll<T> {
  const [state, setState] = useState<Poll<T>>({ data: null, error: null, stale: true });
  const lastPath = useRef<string | null>(null);

  useEffect(() => {
    if (path === null) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let ctrl: AbortController | undefined;
    let busy = false; // a request is on its way; it sets the next timer
    let due = false; // a load was skipped because the page was hidden

    const run = async () => {
      due = document.hidden;
      if (due) return; // onVisible continues
      busy = true;
      ctrl = new AbortController();
      setState((s) => ({ ...s, stale: true }));
      try {
        const data = await getDoc<T>(path, ctrl.signal);
        if (!cancelled) setState({ data, error: null, stale: false });
      } catch (e) {
        if (cancelled || (e instanceof DOMException && e.name === "AbortError")) return;
        setState((s) => ({ data: s.data, error: e as Error, stale: false }));
      } finally {
        busy = false;
      }
      if (!cancelled && intervalMs > 0) timer = setTimeout(run, intervalMs);
    };
    // A new path means different data: never show the previous path's.
    if (lastPath.current !== path) setState({ data: null, error: null, stale: true });
    lastPath.current = path;
    run();
    const onVisible = () => {
      if (document.hidden || busy || (intervalMs <= 0 && !due)) return;
      clearTimeout(timer);
      run();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      cancelled = true;
      clearTimeout(timer);
      ctrl?.abort();
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [path, intervalMs, refreshKey]);

  return state;
}
