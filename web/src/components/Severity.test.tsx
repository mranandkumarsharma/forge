import { render } from "@testing-library/react";
import { SeverityBadge } from "./Severity";

test("severity is never conveyed by color alone", () => {
  for (const [sev, label] of [["error", "Error"], ["warning", "Warning"], ["info", "Note"]] as const) {
    const { container, unmount } = render(<SeverityBadge severity={sev} />);
    expect(container.textContent).toBe(label);
    expect(container.querySelector("svg")).not.toBeNull();
    unmount();
  }
});
