import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { setToken } from "./api";
import { ActionProvider, useActions } from "./components/Actions";
import { HomeView } from "./views/Home";
import { CleanupView } from "./views/Cleanup";

const doc = (command: string, data: unknown) => new Response(JSON.stringify({ schema_version: 1, command, data }));

interface Call {
  url: string;
  method: string;
  body: unknown;
}

function mockServer(routes: Record<string, (body: unknown) => Response>): Call[] {
  const calls: Call[] = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = String(input);
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ url, method: init?.method ?? "GET", body });
    for (const [pattern, handler] of Object.entries(routes)) {
      if (url.includes(pattern)) return handler(body);
    }
    return new Response(JSON.stringify({ error: "no route" }), { status: 404 });
  });
  return calls;
}

const plan = { id: "p1", kind: "process.stop", title: "Stop node (PID 42)", steps: ["Stop node (PID 42, started Dec 11 10:00:00)"], warnings: ["It is listening on port 3000"], expires_at: "" };

beforeEach(() => {
  vi.restoreAllMocks();
  setToken("a".repeat(64));
});

function Trigger() {
  const { act } = useActions();
  return <button onClick={() => act({ kind: "process.stop", pid: 42, start_time_ms: 5 })}>stop it</button>;
}

test("an action runs only after the user confirms the server's plan", async () => {
  const calls = mockServer({
    "actions/preview": () => doc("action-preview", plan),
    "actions/p1/execute": () => doc("action-result", { plan_id: "p1", title: plan.title, ok: true, steps: [{ description: plan.steps[0], ok: true, detail: "exited" }] }),
  });
  render(
    <ActionProvider>
      <Trigger />
    </ActionProvider>,
  );
  fireEvent.click(screen.getByText("stop it"));
  const dialog = await screen.findByRole("dialog");
  expect(within(dialog).getByText("Stop node (PID 42)?")).toBeTruthy();
  expect(within(dialog).getByText(/listening on port 3000/)).toBeTruthy();
  expect(calls.some((c) => c.url.includes("execute"))).toBe(false);
  // Cancel is focused, so Enter cannot confirm by accident.
  expect(document.activeElement?.textContent).toBe("Cancel");

  fireEvent.click(within(dialog).getByText("Confirm"));
  await screen.findByText("Done");
  expect(screen.getByText("exited")).toBeTruthy();
  const exec = calls.filter((c) => c.url.includes("execute"));
  expect(exec).toHaveLength(1);
  expect(exec[0]!.method).toBe("POST");
});

test("cancel never executes", async () => {
  const calls = mockServer({ "actions/preview": () => doc("action-preview", plan) });
  render(
    <ActionProvider>
      <Trigger />
    </ActionProvider>,
  );
  fireEvent.click(screen.getByText("stop it"));
  fireEvent.click(await screen.findByText("Cancel"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(calls.some((c) => c.url.includes("execute"))).toBe(false);
});

test("a refused preview explains why and offers nothing to confirm", async () => {
  mockServer({ "actions/preview": () => new Response(JSON.stringify({ error: "postgres (PID 20) belongs to another user" }), { status: 409 }) });
  render(
    <ActionProvider>
      <Trigger />
    </ActionProvider>,
  );
  fireEvent.click(screen.getByText("stop it"));
  expect(await screen.findByText(/belongs to another user/)).toBeTruthy();
  expect(screen.queryByText("Confirm")).toBeNull();
});

const homeDoc = {
  snapshot_id: 1, taken_at: "2026-12-11T10:00:00Z", collectors: [], other_findings: [],
  projects: [
    {
      root: "/Users/me/code/shop", markers: ["package.json"], name: "shop", active: true, branch: "main", changes: 3,
      processes: [
        { pid: 42, start_time_ms: 5, own: true, name: "node", confidence: "medium", evidence: "cwd", ports: [3100] },
        { pid: 43, start_time_ms: 6, own: true, name: "zsh", confidence: "medium", evidence: "cwd", ports: [] },
      ],
      ports: [3100], containers: [], watching: [],
      suggestions: [{ name: "shop", port: 3100, project: "/Users/me/code/shop", source: "package.json: npm run dev" }],
      findings: [], container_details: [],
      cpu_percent: 12.5, rss_bytes: 512 * 1024 ** 2,
      runnables: [{ id: "r1", project: "/Users/me/code/shop", name: "dev", kind: "process", argv: ["pnpm", "run", "dev"], display: "pnpm run dev", source: "package.json", has_log: true }],
    },
    { root: "/Users/me/code/idle", markers: ["go.mod"], name: "idle", active: false, changes: null, processes: [], ports: [], containers: [], watching: [], suggestions: [], findings: [], container_details: [], runnables: [], cpu_percent: null, rss_bytes: 0 },
  ],
};

test("project home shows running projects with git state, ports, and suggestions to watch", async () => {
  const calls = mockServer({ "/home": () => doc("home", homeDoc), "/watch": () => doc("watch", { expectations: 1 }) });
  render(
    <ActionProvider>
      <HomeView interval={0} onOpenFinding={() => {}} />
    </ActionProvider>,
  );
  const card = await screen.findByRole("article", { name: "Project shop" });
  expect(within(card).getByText(/3 changed/)).toBeTruthy();
  expect(within(card).getByRole("link", { name: ":3100" }).getAttribute("href")).toBe("http://localhost:3100");
  expect(screen.queryByRole("article", { name: "Project idle" })).toBeNull(); // idle hidden by default
  expect(within(card).getByText("1 server")).toBeTruthy();
  expect(within(card).getByText(/CPU 13% · memory 512 MiB · 2 processes/)).toBeTruthy();
  expect(within(card).getByText(/Other processes in this folder \(1\)/)).toBeTruthy(); // the shell is folded away

  fireEvent.click(within(card).getByText("Watch"));
  await waitFor(() => expect(calls.some((c) => c.url.includes("/watch"))).toBe(true));
  const w = calls.find((c) => c.url.includes("/watch"))!;
  expect(w.body).toEqual({ name: "shop", port: 3100, project: "/Users/me/code/shop" });

  fireEvent.click(screen.getByLabelText(/Show idle projects/));
  expect(await screen.findByRole("article", { name: "Project idle" })).toBeTruthy();
});

test("cleanup scans, then previews only the selected items", async () => {
  const scan = {
    at: "2026-12-11T10:00:00Z", total_bytes: 3 * 1024 ** 3, notes: ["Files are moved to the Trash."],
    candidates: [
      { id: "aa", kind: "dependencies", title: "node_modules in shop", path: "/Users/me/code/shop/node_modules", bytes: 2 * 1024 ** 3, complete: true, why: "Recreated by npm install." },
      { id: "bb", kind: "cache", title: "Go build cache", path: "/Users/me/Library/Caches/go-build", bytes: 1024 ** 3, complete: true, why: "Go rebuilds it." },
    ],
  };
  const calls = mockServer({
    "cleanup/scan": () => doc("cleanup", scan),
    "/cleanup": () => doc("cleanup", { at: "0001-01-01T00:00:00Z", candidates: [], total_bytes: 0, notes: [] }),
    "actions/preview": () => doc("action-preview", { ...plan, kind: "cleanup", title: "Clean up 1 item(s)" }),
  });
  render(
    <ActionProvider>
      <CleanupView />
    </ActionProvider>,
  );
  fireEvent.click(screen.getByText("Scan for reclaimable space"));
  await screen.findByText("node_modules in shop");
  fireEvent.click(screen.getByLabelText("Select Go build cache"));
  fireEvent.click(screen.getByText(/Clean up 1 selected \(1.0 GiB\)/));
  await screen.findByRole("dialog");
  const preview = calls.find((c) => c.url.includes("actions/preview"))!;
  expect(preview.body).toEqual({ kind: "cleanup", candidates: ["bb"] });
});

test("start runs only through the confirmation flow, and logs open in a viewer", async () => {
  const calls = mockServer({
    "/home": () => doc("home", homeDoc),
    "actions/preview": () => doc("action-preview", { ...plan, kind: "project.start", title: "Start shop: pnpm run dev" }),
    "/logs": () => doc("logs", { source: "/Users/me/Library/Logs/Forge/shop-dev.log", text: "ready on :3100" }),
  });
  render(
    <ActionProvider>
      <HomeView interval={0} onOpenFinding={() => {}} />
    </ActionProvider>,
  );
  const card = await screen.findByRole("article", { name: "Project shop" });
  fireEvent.click(within(card).getByText("Start…"));
  await screen.findByText("Start shop: pnpm run dev?");
  const preview = calls.find((c) => c.url.includes("actions/preview"))!;
  expect(preview.body).toEqual({ kind: "project.start", project: "/Users/me/code/shop", runnable: "r1" });
  expect(calls.some((c) => c.url.includes("execute"))).toBe(false);
  fireEvent.click(screen.getByText("Cancel"));

  fireEvent.click(within(card).getByText("Logs"));
  expect(await screen.findByText("ready on :3100")).toBeTruthy();
  expect(calls.some((c) => c.url.includes("logs?runnable=r1"))).toBe(true);
});

test("a preview that arrives after closing does not reopen the dialog", async () => {
  let answer: (r: Response) => void = () => {};
  vi.spyOn(globalThis, "fetch").mockImplementation(() => new Promise((ok) => (answer = ok)));
  render(
    <ActionProvider>
      <Trigger />
    </ActionProvider>,
  );
  fireEvent.click(screen.getByText("stop it"));
  await screen.findByText("Preparing a preview…");
  fireEvent.keyDown(window, { key: "Escape" });
  expect(screen.queryByRole("dialog")).toBeNull();
  answer(doc("action-preview", plan));
  await new Promise((r) => setTimeout(r, 20));
  expect(screen.queryByRole("dialog")).toBeNull();
});
