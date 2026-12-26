import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { postDoc } from "../api";
import type { ActionRequest, ActionResult, Plan } from "../types";

type Phase =
  | { kind: "idle" }
  | { kind: "previewing"; req: ActionRequest }
  | { kind: "confirm"; plan: Plan; onDone?: () => void }
  | { kind: "running"; plan: Plan }
  | { kind: "done"; result: ActionResult }
  | { kind: "error"; message: string };

interface Ctx {
  /** act previews req and asks the user to confirm before anything runs.
   *  onDone runs after the action executed. */
  act: (req: ActionRequest, onDone?: () => void) => void;
  /** version increases after every executed action, so views can refresh. */
  version: number;
}

const ActionContext = createContext<Ctx>({ act: () => {}, version: 0 });

export const useActions = () => useContext(ActionContext);

const DANGEROUS = new Set(["process.kill", "cleanup", "project.stop"]);

// ActionProvider owns the single confirmation dialog. Every change in the
// UI goes through it: preview (server builds the exact plan), confirm,
// execute, show the per-step result.
export function ActionProvider({ children }: { children: ReactNode }) {
  const [phase, setPhase] = useState<Phase>({ kind: "idle" });
  const [version, setVersion] = useState(0);
  const latest = useRef(0); // counts previews asked for and closed

  const act = useCallback((req: ActionRequest, onDone?: () => void) => {
    const mine = ++latest.current;
    // An answer that comes after the dialog was closed must not reopen it.
    const show = (p: Phase) => mine === latest.current && setPhase(p);
    setPhase({ kind: "previewing", req });
    postDoc<Plan>("actions/preview", req)
      .then((plan) => show({ kind: "confirm", plan, onDone }))
      .catch((e: Error) => show({ kind: "error", message: e.message }));
  }, []);

  const confirm = (plan: Plan, onDone?: () => void) => {
    setPhase({ kind: "running", plan });
    postDoc<ActionResult>(`actions/${plan.id}/execute`, {})
      .then((result) => {
        setPhase({ kind: "done", result });
        setVersion((v) => v + 1);
        onDone?.();
      })
      .catch((e: Error) => setPhase({ kind: "error", message: e.message }));
  };
  const close = () => {
    latest.current++;
    setPhase({ kind: "idle" });
  };

  return (
    <ActionContext.Provider value={{ act, version }}>
      {children}
      {phase.kind !== "idle" && <Dialog phase={phase} onConfirm={confirm} onClose={close} />}
    </ActionContext.Provider>
  );
}

function Dialog({ phase, onConfirm, onClose }: { phase: Phase; onConfirm: (p: Plan, onDone?: () => void) => void; onClose: () => void }) {
  const confirmRef = useRef<HTMLButtonElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    // Focus Cancel by default so Enter never confirms by accident.
    closeRef.current?.focus();
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && phase.kind !== "running" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [phase.kind, onClose]);

  return (
    <div className="modal-backdrop" onMouseDown={(e) => e.target === e.currentTarget && phase.kind !== "running" && onClose()}>
      <div className="modal" role="dialog" aria-modal="true" aria-labelledby="action-title">
        {phase.kind === "previewing" && <p>Preparing a preview…</p>}
        {phase.kind === "error" && (
          <>
            <h2 id="action-title">Can't do that</h2>
            <p>{phase.message}</p>
          </>
        )}
        {(phase.kind === "confirm" || phase.kind === "running") && (
          <>
            <h2 id="action-title">{phase.plan.title}?</h2>
            <p className="muted">Forge will do exactly this, after checking each target is still the same:</p>
            <ol className="plan-steps">
              {phase.plan.steps.map((s, i) => (
                <li key={i}>{s}</li>
              ))}
            </ol>
            {phase.plan.warnings.length > 0 && (
              <div className="banner warn">
                {phase.plan.warnings.map((w, i) => (
                  <p key={i}>{w}</p>
                ))}
              </div>
            )}
          </>
        )}
        {phase.kind === "done" && (
          <>
            <h2 id="action-title">{phase.result.ok ? "Done" : "Finished with problems"}</h2>
            <ul className="plan-steps result">
              {phase.result.steps.map((s, i) => (
                <li key={i} className={s.ok ? "ok" : "bad"}>
                  <span aria-label={s.ok ? "succeeded" : "failed"}>{s.ok ? "✓" : "✕"}</span> {s.description}
                  {s.detail && <div className="muted">{s.detail}</div>}
                </li>
              ))}
            </ul>
            <p className="muted">Recorded in Activity.</p>
          </>
        )}
        <div className="modal-buttons">
          <button ref={closeRef} className="btn" onClick={onClose} disabled={phase.kind === "running"}>
            {phase.kind === "confirm" ? "Cancel" : "Close"}
          </button>
          {(phase.kind === "confirm" || phase.kind === "running") && (
            <button
              ref={confirmRef}
              className={`btn ${DANGEROUS.has(phase.plan.kind) ? "danger" : "primary"}`}
              onClick={() => phase.kind === "confirm" && onConfirm(phase.plan, phase.onDone)}
              disabled={phase.kind === "running"}
            >
              {phase.kind === "running" ? "Working…" : "Confirm"}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
