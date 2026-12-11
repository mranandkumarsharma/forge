import { render, screen, waitFor } from "@testing-library/react";
import { App } from "./App";
import { setToken } from "./api";

const doc = (command: string, data: unknown) => new Response(JSON.stringify({ schema_version: 1, command, data }));

const inspect = {
  snapshot_id: 1, taken_at: "2026-12-11T10:00:00Z", collectors: [{ collector: "processes", status: "partial", warnings: [{ collector: "processes", kind: "permission_denied", message: "working directory not visible for 3 processes" }] }],
  host: { os_version: "27.2", arch: "arm64", cpu_count: 8, cpu_percent: 12.5, mem_total_bytes: 16 * 1024 ** 3, mem_available_bytes: 8 * 1024 ** 3, mem_pressure: 1 },
  process_count: 400, top_cpu: [], top_memory: [], tcp_listeners: [], filesystems: [], running_containers: null,
};
const health = {
  snapshot_id: 1, taken_at: "2026-12-11T10:00:00Z", collectors: [], expectations_configured: 0,
  findings: [{ id: "container.unhealthy:abcdef", rule_id: "container.unhealthy", severity: "error", title: "Container api is unhealthy", explanation: "", subject: { kind: "container", key: "c", label: "container api" }, evidence: [], confidence: "high", next_step: "" }],
};

beforeEach(() => {
  sessionStorage.clear();
  vi.restoreAllMocks();
});

test("without a token, explains how to open the dashboard", () => {
  render(<App hasToken={false} />);
  expect(screen.getByText(/No session token/)).toBeTruthy();
});

test("overview shows host tiles, findings with labels, and limitations", async () => {
  setToken("a".repeat(64));
  sessionStorage.setItem("forge.tab", "Overview");
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = String(input);
    if (url.includes("/status")) return doc("status", { version: "vtest", min_interval_ms: 2000 });
    if (url.includes("/inspect")) return doc("inspect", inspect);
    if (url.includes("/health")) return doc("health", health);
    return new Response("{}", { status: 404 });
  });
  render(<App hasToken={true} />);
  await waitFor(() => expect(screen.getByText("12.5%")).toBeTruthy());
  expect(screen.getAllByText("Container api is unhealthy").length).toBeGreaterThan(0);
  expect(screen.getAllByText("Error").length).toBeGreaterThan(0);
  expect(screen.getByText(/working directory not visible/)).toBeTruthy();
  expect(screen.queryByText(/Add expectations/)).toBeNull(); // hint only when there are no findings
  expect(screen.getByRole("tab", { name: /Findings/ }).textContent).toContain("1");
});
