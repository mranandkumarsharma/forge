import { fireEvent, render, screen } from "@testing-library/react";
import { LineChart, niceMax, niceMaxBytes, niceMaxCount, segments, ticksFor } from "./LineChart";
import type { Point } from "../types";

const at = (min: number, v: number): Point => ({ t: new Date(Date.UTC(2026, 0, 1, 0, min)).toISOString(), v });
const since = new Date(Date.UTC(2026, 0, 1, 0, 0));
const until = new Date(Date.UTC(2026, 0, 1, 2, 0));

test("niceMax rounds to clean values", () => {
  expect(niceMax(0)).toBe(1);
  expect(niceMax(7)).toBe(10);
  expect(niceMax(180)).toBe(200);
  expect(niceMax(2300)).toBe(2500);
});

test("segments break the line across missing snapshots", () => {
  const pts = [at(0, 1), at(5, 1), at(10, 1), at(15, 1), at(90, 1), at(95, 1)];
  const s = segments(pts);
  expect(s.map((x) => x.length)).toEqual([4, 2]);
});

test("renders one line, an end label, and no legend", () => {
  const { container } = render(<LineChart title="CPU busy" points={[at(0, 10), at(5, 20), at(10, 30)]} since={since} until={until} format={(v) => `${v}%`} />);
  expect(container.querySelectorAll("path.line")).toHaveLength(1);
  expect(container.querySelector("text.endlabel")?.textContent).toBe("30%");
  expect(container.querySelector(".legend")).toBeNull();
  expect(screen.getByRole("img").getAttribute("aria-label")).toMatch(/latest 30%/);
});

test("keyboard reads values through the tooltip", () => {
  render(<LineChart title="CPU busy" points={[at(0, 10), at(5, 20)]} since={since} until={until} format={(v) => `${v}%`} />);
  const svg = screen.getByRole("img");
  fireEvent.keyDown(svg, { key: "ArrowLeft" });
  expect(screen.getByRole("status").textContent).toContain("20%");
  fireEvent.keyDown(svg, { key: "ArrowLeft" });
  expect(screen.getByRole("status").textContent).toContain("10%");
});

test("table view lists every value", () => {
  render(<LineChart title="Disk" points={[at(0, 1), at(5, 2), at(10, 3)]} since={since} until={until} format={(v) => `${v} GiB`} />);
  fireEvent.click(screen.getByRole("button", { name: "Show table" }));
  expect(screen.getAllByRole("row")).toHaveLength(4);
  expect(screen.getByText("3 GiB")).toBeTruthy();
});

test("empty state explains where data comes from", () => {
  render(<LineChart title="CPU" points={[]} since={since} until={until} format={String} />);
  expect(screen.getByText(/No measurements in this range/)).toBeTruthy();
});

test("byte scales round in binary units", () => {
  const GiB = 1024 ** 3;
  expect(niceMaxBytes(31.7 * GiB)).toBe(50 * GiB);
  expect(niceMaxBytes(14 * GiB)).toBe(20 * GiB);
  expect(niceMaxBytes(900 * GiB)).toBe(1000 * GiB);
});

test("ticks never repeat a label or misplace one", () => {
  const whole = (v: number) => String(Math.round(v));
  expect(ticksFor(1, whole)).toEqual([0, 1]); // 0.5 would read "1" halfway up
  expect(ticksFor(10, whole)).toEqual([0, 5, 10]);
});

test("count scales keep the middle tick whole", () => {
  expect(niceMaxCount(0)).toBe(2);
  expect(niceMaxCount(2.2)).toBe(4); // 2.5 would put 1.25 in the middle
  expect(niceMaxCount(7)).toBe(10);
});
