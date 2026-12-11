import { useEffect, useState } from "react";
import { usePoll } from "./hooks";
import type { Health } from "./types";
import { Overview } from "./views/Overview";
import { ContainersView, PortsView, ProcessesView } from "./views/Tables";
import { HomeView } from "./views/Home";
import { CleanupView } from "./views/Cleanup";
import { ActivityView } from "./views/Activity";
import { ActionProvider } from "./components/Actions";
import { FindingsView } from "./views/Findings";
import { HistoryView } from "./views/History";

const TABS = ["Projects", "Overview", "Processes", "Ports", "Containers", "Findings", "History", "Cleanup", "Activity"] as const;
type Tab = (typeof TABS)[number];

interface Status {
  version: string;
  min_interval_ms: number;
}

const THEMES = ["system", "light", "dark"] as const;
type Theme = (typeof THEMES)[number];

// initialTab honors a ?tab= deep link, then the last tab in this session.
function initialTab(): Tab {
  const fromURL = new URLSearchParams(window.location.search).get("tab");
  const saved = sessionStorage.getItem("forge.tab");
  for (const t of [fromURL, saved]) {
    if (t && (TABS as readonly string[]).includes(t)) return t as Tab;
  }
  return "Projects";
}

export function App({ hasToken }: { hasToken: boolean }) {
  const [tab, setTab] = useState<Tab>(() => initialTab());
  const [finding, setFinding] = useState<string | null>(null);
  const [theme, setTheme] = useState<Theme>(() => (localStorage.getItem("forge.theme") as Theme | null) ?? "system");
  const status = usePoll<Status>(hasToken ? "status" : null, 0);
  const interval = Math.max(status.data?.min_interval_ms ?? 2000, 2000);
  const health = usePoll<Health>(hasToken ? "health" : null, interval);
  const problems = health.data?.findings.filter((f) => f.severity !== "info").length;

  useEffect(() => sessionStorage.setItem("forge.tab", tab), [tab]);
  useEffect(() => {
    localStorage.setItem("forge.theme", theme);
    if (theme === "system") delete document.documentElement.dataset.theme;
    else document.documentElement.dataset.theme = theme;
  }, [theme]);

  if (!hasToken) {
    return (
      <div className="app">
        <div className="topbar">
          <span className="brand">Forge</span>
        </div>
        <div className="banner error">No session token. Open the link that <code>forge dashboard</code> printed in your terminal.</div>
      </div>
    );
  }

  const openFinding = (id: string) => {
    setFinding(id);
    setTab("Findings");
  };

  return (
    <ActionProvider>
    <div className="app">
      <div className="topbar">
        <span className="brand">Forge</span>
        <span className="muted">{status.data?.version}</span>
        <div className="status">
          <span>{health.data ? `Updated ${new Date(health.data.taken_at).toLocaleTimeString()}` : "Connecting…"}</span>
          <span title="Every change asks for confirmation first">Confirm-before-change</span>
          <label>
            <span className="muted">Theme </span>
            <select value={theme} onChange={(e) => setTheme(e.target.value as Theme)} aria-label="Theme">
              {THEMES.map((t) => (
                <option key={t} value={t}>
                  {t}
                </option>
              ))}
            </select>
          </label>
        </div>
      </div>
      <nav className="nav" role="tablist">
        {TABS.map((t) => (
          <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}>
            {t}
            {t === "Findings" && problems !== undefined && problems > 0 && <span className="count">{problems}</span>}
          </button>
        ))}
      </nav>
      <main role="tabpanel" aria-label={tab}>
        {tab === "Overview" && <Overview interval={interval} onOpenFinding={openFinding} />}
        {tab === "Processes" && <ProcessesView interval={interval} />}
        {tab === "Ports" && <PortsView interval={interval} />}
        {tab === "Containers" && <ContainersView interval={interval} />}
        {tab === "Projects" && <HomeView interval={interval} onOpenFinding={openFinding} />}
        {tab === "Findings" && <FindingsView interval={interval} selected={finding} onSelect={setFinding} />}
        {tab === "History" && <HistoryView />}
        {tab === "Cleanup" && <CleanupView />}
        {tab === "Activity" && <ActivityView />}
      </main>
    </div>
    </ActionProvider>
  );
}
