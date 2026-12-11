import { usePoll } from "../hooks";
import { dateTime } from "../format";
import type { ActionRecord } from "../types";
import { useActions } from "../components/Actions";
import { ErrorBanner } from "./common";

// ActivityView is the audit log: every change Forge made, and its outcome.
export function ActivityView() {
  const { version } = useActions();
  const { data, error } = usePoll<ActionRecord[]>("actions/history", 0, version);
  return (
    <div>
      <ErrorBanner error={error} />
      <div className="card">
        <h2>Actions Forge has taken</h2>
        {data && data.length === 0 && <div className="empty">None yet. Every stop, restart, or cleanup you confirm is recorded here.</div>}
        {data && data.length > 0 && (
          <table>
            <thead>
              <tr>
                <th>When</th>
                <th>Action</th>
                <th>Result</th>
              </tr>
            </thead>
            <tbody>
              {data.map((a) => (
                <tr key={a.id}>
                  <td style={{ whiteSpace: "nowrap" }}>{dateTime(a.executed_at)}</td>
                  <td>
                    {a.title}
                    <ul style={{ margin: "4px 0 0", paddingLeft: 18 }}>
                      {a.steps.map((s, i) => (
                        <li key={i} className="muted">
                          {s.ok ? "✓" : "✕"} {s.description}
                          {s.detail ? ` — ${s.detail}` : ""}
                        </li>
                      ))}
                    </ul>
                  </td>
                  <td>{a.ok ? "Succeeded" : "Problems"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}
