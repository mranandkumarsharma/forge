import type { ReactNode } from "react";

export function StatTile({ label, value, sub, children }: { label: string; value: ReactNode; sub?: ReactNode; children?: ReactNode }) {
  return (
    <div className="tile">
      <div className="label">{label}</div>
      <div className="value">{value}</div>
      {children}
      {sub !== undefined && <div className="sub">{sub}</div>}
    </div>
  );
}

// Meter: a single ratio against its limit. The fill color carries severity;
// the track is a lighter step of the same ramp. The value is also in text.
export function Meter({ fraction, warnAt = 0.8, criticalAt = 0.9, label }: { fraction: number | null; warnAt?: number; criticalAt?: number; label: string }) {
  if (fraction === null) return null;
  const f = Math.min(Math.max(fraction, 0), 1);
  const level = f >= criticalAt ? "critical" : f >= warnAt ? "warning" : "";
  return (
    <div className={`meter ${level}`} role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(f * 100)}>
      <div style={{ width: `${f * 100}%` }} />
    </div>
  );
}
