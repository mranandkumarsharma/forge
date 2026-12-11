// Types for the documents in docs/json-contract.md (schema version 1).
// `null` always means "not observed", never zero.

export interface Envelope<T> {
  schema_version: number;
  command: string;
  data: T;
}

export type Severity = "info" | "warning" | "error";
export type Confidence = "high" | "medium" | "low";

export interface Warning {
  collector: string;
  kind: string;
  message: string;
}

export interface CollectorRun {
  collector: string;
  status: "ok" | "partial" | "failed";
  fail_kind?: string;
  error?: string;
  warnings?: Warning[];
}

export interface Host {
  os_version: string;
  arch: string;
  cpu_count: number;
  cpu_percent: number | null;
  mem_total_bytes: number;
  mem_available_bytes: number | null;
  mem_pressure: number | null;
}

export interface Process {
  pid: number;
  start_time: string;
  ppid: number;
  uid: number;
  name: string;
  own: boolean;
  exe_path: string | null;
  cwd: string | null;
  cpu_percent: number | null;
  rss_bytes: number | null;
  user: string;
  start_time_ms: number;
}

export interface Listener {
  protocol: "tcp" | "udp";
  family: string;
  address: string;
  port: number;
  pid: number | null;
  source: string;
  process_name: string | null;
  user: string | null;
  container?: string;
}

export interface Filesystem {
  mount_point: string;
  type: string;
  read_only: boolean;
  total_bytes: number;
  used_bytes: number;
  available_bytes: number;
}

export interface PortBinding {
  host_ip: string;
  host_port: number;
  container_port: number;
  protocol: string;
}

export interface Container {
  id: string;
  name: string;
  image: string;
  state: string;
  status: string;
  health: string | null;
  ports: PortBinding[];
  compose_project?: string;
  compose_service?: string;
}

export interface Evidence {
  label: string;
  value: string;
  source: string;
}

export interface Finding {
  id: string;
  rule_id: string;
  severity: Severity;
  title: string;
  explanation: string;
  subject: { kind: string; key: string; label: string };
  evidence: Evidence[];
  confidence: Confidence;
  next_step: string;
}

export interface StoredFinding extends Finding {
  snapshot_id: number;
  taken_at: string;
  command: string;
  first_seen: string;
  occurrences: number;
}

interface Collected {
  snapshot_id: number;
  taken_at: string;
  collectors: CollectorRun[];
}

export interface Inspect extends Collected {
  host: Host | null;
  process_count: number;
  top_cpu: Process[];
  top_memory: Process[];
  tcp_listeners: Listener[];
  filesystems: Filesystem[];
  running_containers: Container[] | null;
}

export interface ProcessRow extends Process {
  project: string | null;
  project_confidence: Confidence | null;
}

export interface Processes extends Collected {
  processes: ProcessRow[];
}

export interface Ports extends Collected {
  listeners: Listener[];
}

export interface Docker extends Collected {
  docker: {
    engine: { context: string; kind: string; version: string };
    containers: Container[];
    images: { id: string; tags: string[] | null; size_bytes: number }[] | null;
    volumes: { name: string }[] | null;
  } | null;
}

export interface LinkedProcess {
  pid: number;
  name: string;
  confidence: Confidence;
  evidence: string;
}

export interface Project {
  root: string;
  markers: string[];
  processes: LinkedProcess[];
  ports: number[];
  containers: string[];
}

export interface Projects extends Collected {
  roots: string[];
  projects: Project[];
}

export interface Health extends Collected {
  findings: Finding[];
  expectations_configured: number;
}

export interface Point {
  t: string;
  v: number;
}

export interface Series {
  metric: string;
  unit: "percent" | "bytes" | "count";
  points: Point[];
  bucketed: boolean;
}

export interface Change {
  kind: "added" | "removed" | "changed";
  entity: string;
  before?: string;
  after?: string;
}

export interface Comparison {
  from: { taken_at: string } | null;
  to: { taken_at: string } | null;
  changes: Change[];
}

export interface History {
  snapshots: { id: number; taken_at: string; command: string }[];
  largest_gap_ns: number;
  containers: Comparison;
  ports: Comparison;
  findings: Comparison;
}

// ---- actions ----

export type ActionKind =
  | "process.stop"
  | "process.kill"
  | "container.stop"
  | "container.start"
  | "container.restart"
  | "port.free"
  | "project.stop"
  | "project.start"
  | "cleanup";

export interface ActionRequest {
  kind: ActionKind;
  pid?: number;
  start_time_ms?: number;
  container_id?: string;
  port?: number;
  project?: string;
  candidates?: string[];
  runnable?: string;
}

export interface Plan {
  id: string;
  kind: ActionKind;
  title: string;
  steps: string[];
  warnings: string[];
  expires_at: string;
}

export interface StepResult {
  description: string;
  ok: boolean;
  detail?: string;
}

export interface ActionResult {
  plan_id: string;
  title: string;
  ok: boolean;
  steps: StepResult[];
}

export interface ActionRecord {
  id: number;
  kind: string;
  title: string;
  executed_at: string;
  ok: boolean;
  steps: StepResult[];
}

// ---- home ----

export interface Expectation {
  name: string;
  port: number;
  owner?: string;
  project?: string;
  url?: string;
}

export interface Suggestion {
  name: string;
  port: number;
  owner?: string;
  project: string;
  source: string;
}

export interface LinkedProcessFull extends LinkedProcess {
  start_time_ms: number;
  own: boolean;
  ports: number[];
}

export interface ProjectCard {
  root: string;
  markers: string[];
  name: string;
  active: boolean;
  branch?: string;
  detached?: boolean;
  changes: number | null;
  processes: LinkedProcessFull[];
  ports: number[];
  watching: Expectation[];
  suggestions: Suggestion[];
  findings: Finding[];
  container_details: Container[];
  runnables: Runnable[];
  cpu_percent: number | null;
  rss_bytes: number;
}

export interface Home {
  snapshot_id: number;
  taken_at: string;
  projects: ProjectCard[];
  other_findings: Finding[];
  collectors: CollectorRun[];
}

// ---- cleanup ----

export interface CleanupCandidate {
  id: string;
  kind: "dependencies" | "cache" | "docker-image" | "docker-volume" | "docker-build-cache";
  title: string;
  path?: string;
  ref?: string;
  bytes: number;
  complete: boolean;
  why: string;
  warning?: string;
}

export interface CleanupScan {
  at: string;
  candidates: CleanupCandidate[];
  total_bytes: number;
  notes: string[];
}

export interface Runnable {
  id: string;
  project: string;
  name: string;
  kind: "process" | "compose";
  argv: string[];
  display: string;
  source: string;
  running_pid?: number;
  has_log: boolean;
}

export interface Logs {
  source: string;
  text: string;
}
