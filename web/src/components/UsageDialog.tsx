import { useEffect, useMemo } from "react";
import { usePoll } from "../hooks";
import { bytes, pct } from "../format";
import type { Series } from "../types";
import { LineChart } from "./LineChart";

// UsageDialog charts a project's combined CPU and memory over 24 hours.
export function UsageDialog({ name, root, onClose }: { name: string; root: string; onClose: () => void }) {
  const q = `since=24h&project=${encodeURIComponent(root)}`;
  const cpu = usePoll<Series>(`series?metric=project_cpu&${q}`, 60_000);
  const mem = usePoll<Series>(`series?metric=project_memory&${q}`, 60_000);
  const until = useMemo(() => new Date(), [cpu.data, mem.data]); // eslint-disable-line react-hooks/exhaustive-deps
  const since = new Date(until.getTime() - 86_400_000);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="modal logs" role="dialog" aria-modal="true" aria-label={`Usage of ${name}`}>
        <div className="chart-head">
          <h2>{name}: last 24 hours</h2>
          <button onClick={onClose}>Close</button>
        </div>
        <p className="muted">Combined CPU (% of one core) and memory of every process linked to this project, from saved snapshots.</p>
        <LineChart title="CPU" points={cpu.data?.points ?? []} since={since} until={until} format={(v) => pct(v, 0)} />
        <LineChart title="Memory" points={mem.data?.points ?? []} since={since} until={until} format={bytes} unit="bytes" />
      </div>
    </div>
  );
}
