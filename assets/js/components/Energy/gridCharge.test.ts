import { describe, expect, test, vi } from "vite-plus/test";
import api from "@/api";
import {
  gridChargeLegends,
  gridChargeOverview,
  gridChargeSeries,
  loadGridCharge,
  splitGridCharge,
  OVERVIEW_GRID_INDEX,
  type GridChargeBucket,
} from "./gridCharge";
import type { Legend } from "../Sessions/types";
import type { HistorySeries } from "./GroupChart.vue";

vi.mock("@/api", () => ({ default: { get: vi.fn() } }));

const t1 = "2026-12-02T01:45:00Z";
const t2 = "2026-12-02T02:00:00Z";
const t3 = "2026-12-02T02:15:00Z";
const end = (start: string) => new Date(new Date(start).getTime() + 15 * 60 * 1000).toISOString();

const slot = (start: string, energy: number, returnEnergy = 0) => ({
  start,
  end: end(start),
  energy,
  returnEnergy,
});
const grid = (...slots: [string, number][]): HistorySeries => ({
  title: "Grid",
  group: "grid",
  data: slots.map(([s, e]) => slot(s, e)),
});
const charge = (...b: [string, number][]): GridChargeBucket[] =>
  b.map(([start, energy]) => ({ start, end: end(start), energy }));

describe("splitGridCharge", () => {
  test("nothing charged from the grid: the series stay as they are", () => {
    const g = [grid([t1, 1])];
    expect(splitGridCharge(g, [])).toEqual({ grid: g, slots: [], total: 0 });
    expect(splitGridCharge(g, charge([t1, 0])).grid).toBe(g);
  });

  test("grid charging at night: the whole import is the battery part", () => {
    const res = splitGridCharge([grid([t1, 0.8], [t2, 0.8])], charge([t1, 0.8], [t2, 0.8]));
    expect(res.total).toBeCloseTo(1.6);
    expect(res.grid[0]!.data.map((s) => s.energy)).toEqual([0, 0]);
    expect(res.slots.map((s) => s.energy)).toEqual([0.8, 0.8]);
  });

  test("the grid feeds home and battery: only the battery part moves", () => {
    const res = splitGridCharge([grid([t1, 1.5], [t2, 0.5])], charge([t1, 0.5]));
    expect(res.grid[0]!.data.map((s) => s.energy)).toEqual([1, 0.5]);
    expect(res.total).toBeCloseTo(0.5);
  });

  test("never more than the import of the bucket", () => {
    const res = splitGridCharge([grid([t1, 0.4])], charge([t1, 1]));
    expect(res.grid[0]!.data[0]!.energy).toBe(0);
    expect(res.total).toBeCloseTo(0.4);
  });

  test("a bucket without import adds nothing", () => {
    const res = splitGridCharge([grid([t1, 1])], charge([t3, 1]));
    expect(res.total).toBe(0);
  });

  test("two grid meters give it up in their order, the series are not changed", () => {
    const a = grid([t1, 0.3]);
    const b = { ...grid([t1, 1]), title: "Grid 2" };
    const res = splitGridCharge([a, b], charge([t1, 0.5]));
    expect(res.grid[0]!.data[0]!.energy).toBe(0);
    expect(res.grid[1]!.data[0]!.energy).toBeCloseTo(0.8);
    expect(res.slots[0]!.energy).toBeCloseTo(0.5);
    expect(a.data[0]!.energy).toBe(0.3);
  });

  test("buckets match by time, not by the spelling of the time", () => {
    const res = splitGridCharge([grid(["2026-12-02T03:00:00+01:00", 1])], charge([t2, 0.5]));
    expect(res.total).toBeCloseTo(0.5);
  });
});

describe("gridChargeOverview", () => {
  const flow = (): HistorySeries[] =>
    ["self", "charge", "discharge", "grid", "export"].map((title) => ({
      title,
      group: "meter",
      data: [slot(t1, 0, title === "grid" ? 2 : 0), slot(t2, 0, title === "grid" ? 1 : 0)],
    }));

  test("unchanged without grid charging", () => {
    const f = flow();
    const split = splitGridCharge([grid([t1, 2])], []);
    expect(gridChargeOverview(f, split, "T")).toBe(f);
  });

  test("the grid gives up the battery part, a series of its own below it", () => {
    const split = splitGridCharge([grid([t1, 2], [t2, 1])], charge([t1, 1.25]));
    const res = gridChargeOverview(flow(), split, "T");
    expect(res.map((s) => s.title)).toEqual(["self", "charge", "discharge", "grid", "export", "T"]);
    expect(res[OVERVIEW_GRID_INDEX]!.data.map((s) => s.returnEnergy)).toEqual([0.75, 1]);
    expect(res[5]!.data.map((s) => s.returnEnergy)).toEqual([1.25, 0]);
    expect(res[5]!.data.every((s) => s.energy === 0)).toBe(true);
    expect(res[5]!.color).toBeTruthy();
  });
});

describe("gridChargeSeries and legends", () => {
  const g = [grid([t1, 2])];

  test("the grid card gets the battery part as a bar of its own", () => {
    const split = splitGridCharge(g, charge([t1, 0.5]));
    const res = gridChargeSeries(split, g, "T");
    expect(res.map((s) => s.title)).toEqual(["Grid", "T"]);
    expect(res[0]!.data[0]!.energy).toBe(1.5);
    expect(res[1]!.data[0]!.energy).toBe(0.5);
    expect(res[1]!.group).toBe("grid");
  });

  test("unchanged without grid charging", () => {
    const split = splitGridCharge(g, []);
    expect(gridChargeSeries(split, g, "T")).toBe(g);
    const list: Legend[] = [{ label: "x", color: "", value: "1" }];
    expect(gridChargeLegends(list, split, "T", String)).toBe(list);
  });

  test("a legend entry with the sum", () => {
    const split = splitGridCharge(g, charge([t1, 0.5]));
    const list: Legend[] = [{ label: "x", color: "", value: "1" }];
    const res = gridChargeLegends(list, split, "T", (v) => `${v} kWh`);
    expect(res).toHaveLength(2);
    expect(res[1]).toMatchObject({ label: "T", value: "0.5 kWh" });
    expect(list).toHaveLength(1);
  });
});

describe("loadGridCharge", () => {
  test("the buckets of the route", async () => {
    vi.mocked(api.get).mockResolvedValueOnce({ data: charge([t1, 1]) });
    const res = await loadGridCharge(new Date(t1), new Date(t3), "15m");
    expect(res).toHaveLength(1);
    expect(api.get).toHaveBeenCalledWith("gridcharge", expect.anything());
  });

  test("an error leaves the grid as a whole", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.mocked(api.get).mockRejectedValueOnce(new Error("x"));
    expect(await loadGridCharge(new Date(t1), new Date(t3), "15m")).toEqual([]);
  });
});
