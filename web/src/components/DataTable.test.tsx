import { fireEvent, render, screen } from "@testing-library/react";
import { DataTable } from "./DataTable";

interface Row {
  name: string;
  cpu: number;
}
const rows: Row[] = [
  { name: "node", cpu: 50 },
  { name: "postgres", cpu: 5 },
  { name: "<img src=x onerror=alert(1)>", cpu: 1 },
];
const cols = [
  { key: "name", title: "Name", render: (r: Row) => r.name, sort: (r: Row) => r.name },
  { key: "cpu", title: "CPU", render: (r: Row) => r.cpu, sort: (r: Row) => r.cpu, numeric: true },
];

const names = () => screen.getAllByRole("row").slice(1).map((r) => r.firstChild?.textContent);

test("sorts, re-sorts, and filters", () => {
  render(<DataTable rows={rows} columns={cols} rowKey={(r) => r.name} filterText={(r) => r.name} initialSort={{ key: "cpu", desc: true }} />);
  expect(names()[0]).toBe("node");
  fireEvent.click(screen.getByRole("button", { name: /CPU/ }));
  expect(names()[0]).toBe("<img src=x onerror=alert(1)>");
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "post" } });
  expect(names()).toEqual(["postgres"]);
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "zzz" } });
  expect(screen.getByText("No rows match the filter.")).toBeTruthy();
});

test("data is rendered as text, never HTML", () => {
  const { container } = render(<DataTable rows={rows} columns={cols} rowKey={(r) => r.name} />);
  expect(container.querySelector("img")).toBeNull();
});
