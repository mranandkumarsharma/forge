import { useMemo, useState, type ReactNode } from "react";

export interface Column<T> {
  key: string;
  title: string;
  render: (row: T) => ReactNode;
  sort?: (row: T) => number | string;
  numeric?: boolean;
  className?: string;
}

interface Props<T> {
  rows: T[];
  columns: Column<T>[];
  rowKey: (row: T) => string;
  filterText?: (row: T) => string;
  initialSort?: { key: string; desc: boolean };
  onRowClick?: (row: T) => void;
  selectedKey?: string;
  empty?: ReactNode;
  limit?: number;
}

// DataTable: sortable, filterable, renders text only (never HTML).
export function DataTable<T>({ rows, columns, rowKey, filterText, initialSort, onRowClick, selectedKey, empty, limit = 500 }: Props<T>) {
  const [filter, setFilter] = useState("");
  const [sort, setSort] = useState(initialSort);

  const shown = useMemo(() => {
    const f = filter.trim().toLowerCase();
    let out = f && filterText ? rows.filter((r) => filterText(r).toLowerCase().includes(f)) : rows.slice();
    const col = columns.find((c) => c.key === sort?.key);
    if (col?.sort && sort) {
      const get = col.sort;
      out = out.slice().sort((a, b) => {
        const x = get(a);
        const y = get(b);
        const c = typeof x === "number" && typeof y === "number" ? x - y : String(x).localeCompare(String(y));
        return sort.desc ? -c : c;
      });
    }
    return out;
  }, [rows, filter, sort, columns, filterText]);

  return (
    <>
      {filterText && (
        <div className="toolbar">
          <input type="search" placeholder="Filter…" aria-label="Filter rows" value={filter} onChange={(e) => setFilter(e.target.value)} />
          <span className="muted">
            {shown.length} of {rows.length}
          </span>
        </div>
      )}
      {shown.length === 0 ? (
        <div className="empty">{filter ? "No rows match the filter." : (empty ?? "None.")}</div>
      ) : (
        <table>
          <thead>
            <tr>
              {columns.map((c) => (
                <th key={c.key} className={c.numeric ? "num" : undefined} aria-sort={sort?.key === c.key ? (sort.desc ? "descending" : "ascending") : undefined}>
                  {c.sort ? (
                    <button onClick={() => setSort((s) => ({ key: c.key, desc: s?.key === c.key ? !s.desc : c.numeric === true }))}>
                      {c.title}
                      {sort?.key === c.key ? (sort.desc ? " ↓" : " ↑") : ""}
                    </button>
                  ) : (
                    c.title
                  )}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {shown.slice(0, limit).map((r) => {
              const k = rowKey(r);
              return (
                <tr
                  key={k}
                  className={onRowClick ? "clickable" : undefined}
                  onClick={onRowClick ? () => onRowClick(r) : undefined}
                  aria-selected={selectedKey === undefined ? undefined : selectedKey === k}
                  style={selectedKey === k ? { background: "var(--hover)" } : undefined}
                >
                  {columns.map((c) => (
                    <td key={c.key} className={[c.numeric ? "num" : "", c.className ?? ""].join(" ").trim() || undefined}>
                      {c.render(r)}
                    </td>
                  ))}
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      {shown.length > limit && <div className="muted">Showing the first {limit}. Use the filter to narrow.</div>}
    </>
  );
}
