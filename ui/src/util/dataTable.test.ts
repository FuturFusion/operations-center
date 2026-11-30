import { afterEach, expect, test, vi } from "vitest";
import {
  ColumnOverrides,
  DataTableColumn,
  loadColumnOverrides,
  saveColumnOverrides,
  visibleColumns,
} from "util/dataTable";

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

// Required columns take 200, the optional ones 100 each.
const columns: DataTableColumn[] = [
  { name: "Name", width: 100 },
  { name: "Low", optional: true, priority: 1, width: 100 },
  { name: "High", optional: true, priority: 3, width: 100 },
  { name: "Mid", optional: true, priority: 2, width: 100 },
  { name: "Actions", width: 100 },
];

const names = (indexes: number[]) => indexes.map((i) => columns[i].name);

test("hides optional columns by priority as the width shrinks", () => {
  expect(names(visibleColumns(columns, 500, {}))).toEqual([
    "Name",
    "Low",
    "High",
    "Mid",
    "Actions",
  ]);
  expect(names(visibleColumns(columns, 450, {}))).toEqual([
    "Name",
    "High",
    "Mid",
    "Actions",
  ]);
  expect(names(visibleColumns(columns, 250, {}))).toEqual(["Name", "Actions"]);

  // Required columns stay even when they don't fit, unmeasured shows all.
  expect(names(visibleColumns(columns, 50, {}))).toHaveLength(2);
  expect(names(visibleColumns(columns, 0, {}))).toHaveLength(5);
});

test("user choices win and the rest fits around them", () => {
  // Hiding High makes room for Low, showing Low pushes out Mid.
  expect(names(visibleColumns(columns, 400, { High: false }))).toEqual([
    "Name",
    "Low",
    "Mid",
    "Actions",
  ]);
  expect(names(visibleColumns(columns, 400, { Low: true }))).toEqual([
    "Name",
    "Low",
    "High",
    "Actions",
  ]);

  // A required column can't be hidden.
  expect(names(visibleColumns(columns, 500, { Name: false }))).toContain(
    "Name",
  );
});

test.each<{ name: string; stored: string; want: ColumnOverrides }>([
  {
    name: "valid choices",
    stored: '{"Low":true,"High":false}',
    want: { Low: true, High: false },
  },
  {
    name: "non boolean choices",
    stored: '{"Low":true,"High":"no","Mid":null}',
    want: { Low: true },
  },
  { name: "null", stored: "null", want: {} },
  { name: "array", stored: "[true]", want: {} },
  { name: "string", stored: '"Low"', want: {} },
  { name: "number", stored: "1", want: {} },
  { name: "invalid JSON", stored: "{", want: {} },
  { name: "empty", stored: "", want: {} },
])("loads stored choices: $name", ({ stored, want }) => {
  localStorage.setItem("data-table-columns:test", stored);

  expect(loadColumnOverrides("test")).toEqual(want);
});

test.each<{
  name: string;
  method: "setItem" | "removeItem";
  overrides: ColumnOverrides;
}>([
  { name: "save", method: "setItem", overrides: { Low: true } },
  { name: "reset", method: "removeItem", overrides: {} },
])("ignores storage errors on $name", ({ method, overrides }) => {
  const spy = vi.spyOn(Storage.prototype, method).mockImplementation(() => {
    throw new Error("storage unavailable");
  });

  expect(() => saveColumnOverrides("test", overrides)).not.toThrow();
  expect(spy).toHaveBeenCalledOnce();
});
