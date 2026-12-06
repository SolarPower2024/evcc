import { describe, expect, test } from "vite-plus/test";
import { EXPORT_MIN, smallExport, smallExportSeries } from "./smallExport";
import type { HistorySeries } from "./GroupChart.vue";

describe("smallExport", () => {
  const get = (s: string) => Number(s);
  test("off: unchanged", () => {
    expect(smallExport(get, false)).toBe(get);
  });
  test("on: below 25 Wh is 0, from 25 Wh as it is", () => {
    const f = smallExport(get, true);
    expect(f("0.024")).toBe(0);
    expect(f(String(EXPORT_MIN))).toBe(EXPORT_MIN);
    expect(f("0.3")).toBe(0.3);
  });
});

describe("smallExportSeries", () => {
  const series = (): HistorySeries[] => [
    {
      title: "grid",
      group: "grid",
      data: [
        { start: "a", end: "b", energy: 0.5, returnEnergy: 0.01 },
        { start: "b", end: "c", energy: 0.01, returnEnergy: 0.2 },
      ],
    },
    { title: "x", group: "grid", data: [{ start: "a", end: "b", energy: 1, returnEnergy: 0 }] },
  ];
  test("off: unchanged", () => {
    const s = series();
    expect(smallExportSeries(s, false)).toBe(s);
  });
  test("on: only the small export goes, the import stays", () => {
    const [grid, other] = smallExportSeries(series(), true);
    expect(grid!.data.map((d) => d.returnEnergy)).toEqual([0, 0.2]);
    expect(grid!.data.map((d) => d.energy)).toEqual([0.5, 0.01]);
    expect(other).toEqual(series()[1]);
  });
});
