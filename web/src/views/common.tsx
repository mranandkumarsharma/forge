import type { CollectorRun } from "../types";

// Limitations lists collector problems so missing data is never silent.
export function Limitations({ runs }: { runs: CollectorRun[] | undefined }) {
  const lines: string[] = [];
  for (const r of runs ?? []) {
    if (r.status === "failed") lines.push(`${r.collector} unavailable: ${(r.error ?? "").split("\n")[0]}`);
    else if (r.status === "partial") for (const w of r.warnings ?? []) lines.push(`${r.collector}: ${w.message}`);
  }
  if (!lines.length) return null;
  return (
    <div className="banner note">
      <strong>Limitations</strong>
      <ul style={{ margin: "4px 0 0", paddingLeft: 18 }}>
        {lines.map((l) => (
          <li key={l}>{l}</li>
        ))}
      </ul>
    </div>
  );
}

export function ErrorBanner({ error }: { error: Error | null }) {
  if (!error) return null;
  return <div className="banner error">{error.message}</div>;
}
