import { useEffect, useMemo, useState } from "react";
import { getDoc, postDoc } from "../api";
import { bytes, dateTime, home } from "../format";
import type { CleanupScan } from "../types";
import { useActions } from "../components/Actions";
import { ErrorBanner } from "./common";

const KIND_LABEL: Record<string, string> = {
  dependencies: "Dependencies",
  cache: "Cache",
  "docker-image": "Docker image",
  "docker-volume": "Docker volume",
  "docker-build-cache": "Docker build cache",
};

export function CleanupView() {
  const { act } = useActions();
  const [scan, setScan] = useState<CleanupScan | null>(null);
  const [scanning, setScanning] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  const runScan = () => {
    setScanning(true);
    setError(null);
    postDoc<CleanupScan>("cleanup/scan", {})
      .then((s) => {
        setScan(s);
        setSelected(new Set());
      })
      .catch((e: Error) => setError(e))
      .finally(() => setScanning(false));
  };

  // Show the previous scan if there is one; rescan after a cleanup ran.
  useEffect(() => {
    getDoc<CleanupScan>("cleanup")
      .then((s) => s.candidates && s.at && !s.at.startsWith("0001") && setScan(s))
      .catch(() => {});
  }, []);

  const chosenBytes = useMemo(
    () => (scan?.candidates ?? []).filter((c) => selected.has(c.id)).reduce((n, c) => n + c.bytes, 0),
    [scan, selected],
  );
  const toggle = (id: string) =>
    setSelected((s) => {
      const n = new Set(s);
      if (n.has(id)) n.delete(id);
      else n.add(id);
      return n;
    });

  return (
    <div>
      <div className="toolbar">
        <button className="btn primary" onClick={runScan} disabled={scanning}>
          {scanning ? "Scanning… (this can take a few seconds)" : scan ? "Scan again" : "Scan for reclaimable space"}
        </button>
        {scan && (
          <span className="muted">
            {bytes(scan.total_bytes)} found · scanned {dateTime(scan.at)}
          </span>
        )}
        {selected.size > 0 && (
          <button className="btn danger" onClick={() => act({ kind: "cleanup", candidates: [...selected] }, runScan)}>
            Clean up {selected.size} selected ({bytes(chosenBytes)})…
          </button>
        )}
      </div>
      <ErrorBanner error={error} />
      {!scan && !scanning && (
        <div className="card">
          <p style={{ marginTop: 0 }}>Forge looks for space that tools can recreate on their own:</p>
          <ul>
            <li>node_modules folders in your projects</li>
            <li>Go, npm, pip, Yarn, pnpm, Cargo, Homebrew caches and Xcode DerivedData</li>
            <li>Docker images and volumes no container uses, and the build cache</li>
          </ul>
          <p className="muted">Scanning only reads. Nothing is removed until you select items and confirm; folders go to the Trash.</p>
        </div>
      )}
      {scan && (
        <div className="card">
          {scan.candidates.length === 0 ? (
            <div className="empty">Nothing worth cleaning up.</div>
          ) : (
            <table>
              <thead>
                <tr>
                  <th />
                  <th>Item</th>
                  <th className="num">Size</th>
                  <th>Why it is safe</th>
                </tr>
              </thead>
              <tbody>
                {scan.candidates.map((c) => (
                  <tr key={c.id} className="clickable" onClick={() => toggle(c.id)}>
                    <td>
                      <input type="checkbox" aria-label={`Select ${c.title}`} checked={selected.has(c.id)} onChange={() => toggle(c.id)} onClick={(e) => e.stopPropagation()} />
                    </td>
                    <td>
                      {c.title}
                      <div className="muted mono">{c.path ? home(c.path) : KIND_LABEL[c.kind]}</div>
                      {c.warning && <div className="banner warn" style={{ margin: "6px 0 0" }}>{c.warning}</div>}
                    </td>
                    <td className="num">
                      {c.complete ? "" : "≥ "}
                      {bytes(c.bytes)}
                    </td>
                    <td className="muted">{c.why}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {scan.notes.map((n) => (
            <p key={n} className="muted">
              {n}
            </p>
          ))}
        </div>
      )}
    </div>
  );
}
