import { describe, expect, test, vi } from "vite-plus/test";
import api from "@/api";
import {
  gridChargeFlowColor,
  gridChargeLegends,
  gridChargeOverview,
  gridChargeSeries,
  gridChargeUsage,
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

  test("the charging above the line gives up the grid part, never more than the charge", () => {
    const f = flow();
    f[1] = { ...f[1]!, data: [slot(t1, 0.6), slot(t2, 0.5)] };
    const split = splitGridCharge([grid([t1, 2], [t2, 1])], charge([t1, 0.6], [t2, 0.9]));
    const batIn = (start: string) => (start === t1 ? 1 : 0.9);
    const res = gridChargeOverview(f, split, "T", batIn);
    // pv charged 0.4 and the grid 0.6 of the 1.0; the second bucket is all grid
    expect(res[1]!.data.map((s) => s.energy)).toEqual([0.4, 0]);
    res[1]!.data.forEach((s, i) => {
      const charged = s.energy + res[5]!.data[i]!.returnEnergy;
      expect(charged).toBeLessThanOrEqual(batIn(s.start) + 1e-9);
    });
  });

  test("only PV charges: the charging stays as it is", () => {
    const f = flow();
    f[1] = { ...f[1]!, data: [slot(t1, 0.5), slot(t2, 0.5)] };
    const split = splitGridCharge([grid([t1, 2], [t2, 1])], charge([t3, 1]));
    expect(gridChargeOverview(f, split, "T", () => 0.5)).toBe(f);
  });
});

const sum = (s: HistorySeries[]) =>
  s.reduce((a, x) => a + x.data.reduce((b, d) => b + d.energy + d.returnEnergy, 0), 0);

describe("gridChargeUsage", () => {
  test("gives the grid part an index no other series has", () => {
    const pi = (title: string, paletteIndex: number): HistorySeries => ({
      title,
      group: "meter",
      color: "",
      paletteIndex,
      data: [{ start: t1, end: t2, energy: 0, returnEnergy: 1 }],
    });
    const u = [pi("home", 0), pi("lp", 1), pi("bat", 2), pi("home", 0), pi("export", 4)];
    const res = gridChargeUsage(u, splitGridCharge([grid([t1, 5])], charge([t1, 1])), "T", 2, 1);
    const idx = res.map((s, i) => s.paletteIndex ?? i);
    const charged = res.find((s) => s.title === "T")!;
    expect(idx.filter((x) => x === charged.paletteIndex)).toHaveLength(1);
  });

  const ser = (title: string, ...slots: [string, number, number][]): HistorySeries => ({
    title,
    group: "meter",
    data: slots.map(([s, up, down]) => slot(s, up, down)),
  });
  // home, battery 1, battery 2, home, export
  const usage = (b1: [number, number], b2: [number, number] = [0, 0]): HistorySeries[] => [
    ser("home", [t1, 0.2, 0.1]),
    ser("b1", [t1, ...b1]),
    ser("b2", [t1, ...b2]),
    ser("home", [t1, 0, 0]),
    ser("export", [t1, 0, 0]),
  ];
  const split = (e: number) => splitGridCharge([grid([t1, 5])], charge([t1, e]));
  // [energy, returnEnergy] of the first bucket, rounded against float noise
  const at = (s: HistorySeries) =>
    [s.data[0]!.energy, s.data[0]!.returnEnergy].map((x) => Math.round(x * 1e6) / 1e6);

  test("unchanged without grid charging", () => {
    const u = usage([0.5, 0.2]);
    expect(gridChargeUsage(u, splitGridCharge([grid([t1, 5])], []), "T", 1, 2)).toBe(u);
  });

  test("only PV charges: nothing to cut", () => {
    const u = usage([0.5, 0]);
    expect(gridChargeUsage(u, splitGridCharge([grid([t1, 5])], charge([t3, 1])), "T", 1, 2)).toBe(
      u
    );
  });

  test("the grid charges at night: the whole battery band is orange, below the line first", () => {
    const u = usage([0, 0.8]);
    const res = gridChargeUsage(u, split(0.8), "T", 1, 2);
    expect(res.map((s) => s.title)).toEqual(["home", "T", "b1", "b2", "home", "export"]);
    expect(res[1]!.data[0]).toMatchObject({ energy: 0, returnEnergy: 0.8 });
    expect(res[2]!.data[0]).toMatchObject({ energy: 0, returnEnergy: 0 });
    expect(sum(res)).toBeCloseTo(sum(u));
  });

  test("a part of the band: the rest stays in the battery color", () => {
    const u = usage([0.3, 0.5]);
    const res = gridChargeUsage(u, split(0.6), "T", 1, 2);
    expect(at(res[1]!)).toEqual([0.1, 0.5]);
    expect(at(res[2]!)).toEqual([0.2, 0]);
    expect(sum(res)).toBeCloseTo(sum(u));
  });

  test("below the line first, then above", () => {
    const u = usage([0.5, 0.2]);
    const res = gridChargeUsage(u, split(0.6), "T", 1, 2);
    expect(at(res[1]!)).toEqual([0.4, 0.2]);
    expect(at(res[2]!)).toEqual([0.1, 0]);
  });

  test("two batteries give it up in their order", () => {
    const u = usage([0.1, 0.2], [0.4, 0.3]);
    const res = gridChargeUsage(u, split(0.6), "T", 1, 2);
    // below the line both give up all (0.2 + 0.3), the last 0.1 comes from battery 1 above
    expect(at(res[1]!)).toEqual([0.1, 0.5]);
    expect(at(res[2]!)).toEqual([0, 0]);
    expect(at(res[3]!)).toEqual([0.4, 0]);
    expect(sum(res)).toBeCloseTo(sum(u));
  });

  test("capped by the whole battery band", () => {
    const u = usage([0.1, 0.2]);
    const res = gridChargeUsage(u, split(2), "T", 1, 2);
    expect(res[1]!.data[0]!.energy + res[1]!.data[0]!.returnEnergy).toBeCloseTo(0.3);
    expect(sum(res)).toBeCloseTo(sum(u));
  });

  test("a day bar: PV charging at noon stays, the night part is orange", () => {
    const u: HistorySeries[] = [
      ser("home", [t1, 0, 0]),
      ser("b1", [t1, 0.4, 0.8]), // noon pv above the line, night grid below
      ser("home", [t1, 0, 0]),
    ];
    const res = gridChargeUsage(u, split(0.8), "T", 1, 1);
    expect(res[1]!.data[0]).toMatchObject({ energy: 0, returnEnergy: 0.8 });
    expect(res[2]!.data[0]).toMatchObject({ energy: 0.4, returnEnergy: 0 });
  });

  test("the input is not changed", () => {
    const u = usage([0.5, 0.2]);
    gridChargeUsage(u, split(0.6), "T", 1, 2);
    expect(u[1]!.data[0]).toMatchObject({ energy: 0.5, returnEnergy: 0.2 });
  });
});

describe("gridChargeFlowColor", () => {
  test("only the link grid > battery is orange", () => {
    expect(gridChargeFlowColor("grid", "battery")).toMatch(/^#/);
    expect(gridChargeFlowColor("grid", "battery", "b0")).toMatch(/b0$/);
    for (const [from, to] of [
      ["grid", "home"],
      ["pv", "battery"],
      ["battery", "home"],
      ["grid", "charging"],
    ]) {
      expect(gridChargeFlowColor(from!, to!)).toBe("");
    }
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
    const onError = vi.fn();
    expect(await loadGridCharge(new Date(t1), new Date(t3), "15m", onError)).toEqual([]);
    expect(onError).toHaveBeenCalledOnce();
  });
});
