import type { Severity as Sev } from "../types";

const LABEL: Record<Sev, string> = { error: "Error", warning: "Warning", info: "Note" };

// Status colors never carry meaning alone: each severity has its own icon
// shape and a text label, and the text stays in the text color.
function Icon({ severity }: { severity: Sev }) {
  const common = { width: 14, height: 14, viewBox: "0 0 14 14", "aria-hidden": true } as const;
  switch (severity) {
    case "error":
      return (
        <svg {...common}>
          <circle cx="7" cy="7" r="6.5" fill="currentColor" />
          <path d="M4.5 4.5l5 5M9.5 4.5l-5 5" stroke="var(--surface-1)" strokeWidth="1.6" strokeLinecap="round" />
        </svg>
      );
    case "warning":
      return (
        <svg {...common}>
          <path d="M7 1L13.5 12.5H0.5Z" fill="currentColor" />
          <path d="M7 5v3.5" stroke="#0b0b0b" strokeWidth="1.6" strokeLinecap="round" />
          <circle cx="7" cy="10.6" r="0.9" fill="#0b0b0b" />
        </svg>
      );
    default:
      return (
        <svg {...common}>
          <circle cx="7" cy="7" r="6" fill="none" stroke="currentColor" strokeWidth="1.5" />
          <path d="M7 6.3v3.7" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
          <circle cx="7" cy="4.2" r="0.9" fill="currentColor" />
        </svg>
      );
  }
}

export function SeverityBadge({ severity }: { severity: Sev }) {
  return (
    <span className={`sev ${severity}`}>
      <Icon severity={severity} />
      {LABEL[severity]}
    </span>
  );
}
