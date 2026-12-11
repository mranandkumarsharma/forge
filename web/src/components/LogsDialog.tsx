import { useEffect, useRef } from "react";
import { usePoll } from "../hooks";
import { home } from "../format";
import type { Logs } from "../types";

// LogsDialog shows the tail of a container's or Forge-started process's
// output, refreshing every 2 seconds and staying scrolled to the end.
export function LogsDialog({ title, query, onClose }: { title: string; query: string; onClose: () => void }) {
  const { data, error } = usePoll<Logs>(`logs?${query}`, 2000);
  const pre = useRef<HTMLPreElement>(null);
  const atBottom = useRef(true);

  useEffect(() => {
    const el = pre.current;
    if (el && atBottom.current) el.scrollTop = el.scrollHeight;
  }, [data]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="modal logs" role="dialog" aria-modal="true" aria-label={`Logs: ${title}`}>
        <div className="chart-head">
          <h2>Logs: {title}</h2>
          <button onClick={onClose}>Close</button>
        </div>
        {error && <p className="muted">{error.message}</p>}
        {data && (
          <>
            <p className="muted mono">{home(data.source)} · refreshes every 2 s</p>
            <pre
              ref={pre}
              className="logtext"
              onScroll={(e) => {
                const el = e.currentTarget;
                atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
              }}
            >
              {data.text || "(no output yet)"}
            </pre>
          </>
        )}
      </div>
    </div>
  );
}
