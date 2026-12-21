import { describe, expect, test, vi } from "vite-plus/test";
import api from "@/api";
import {
  feedInEegExportKey,
  feedInEegStats,
  isExportKey,
  feedInSplitTotals,
  importEegLegends,
  importEegSeries,
  loadFeedInSplit,
  ownSeriesColors,
  withoutFeedInEeg,
  type FeedInSplit,
} from "./feedInEeg";
import type { Legend } from "../Sessions/types";
import type { HistorySeries } from "./GroupChart.vue";

vi.mock("@/api", () => ({ default: { get: vi.fn() } }));

const start = "2026-10-05T10:00:00Z";
const end = "2026-10-05T10:15:00Z";

const split = (eeg: number): FeedInSplit[] => [
  {
    start,
    end,
    export: 0,
    eeg,
    standard: 0,
    eegRevenue: 0,
    standardRevenue: 0,
    eegPriced: 0,
    standardPriced: 0,
    importEeg: 0,
    importEegDirect: 0,
    importEegBattery: 0,
  },
];

const bucket = (over: Partial<FeedInSplit>): FeedInSplit => ({ ...split(0)[0]!, ...over });

const t = (key: string) => `t:${key}`;

describe("feedInEegStats", () => {
  const fmt = { money: (v: number) => `${v} EUR`, price: (v: number) => `${v}/kWh` };
  const totals = feedInSplitTotals([
    bucket({
      standard: 4,
      eeg: 2,
      standardRevenue: 0.4,
      eegRevenue: 0.3,
      standardPriced: 4,
      eegPriced: 2,
    }),
    bucket({
      standard: 6,
      eeg: 3,
      standardRevenue: 0.6,
      eegRevenue: 0.45,
      standardPriced: 6,
      eegPriced: 3,
    }),
  ]);

  test("sums the buckets", () => {
    expect(totals.standard).toBe(10);
    expect(totals.eegRevenue).toBeCloseTo(0.75);
  });

  test("cost, revenue and EEG revenue in this order", () => {
    const cost = { import: 2, export: 1, importEnergy: 10, exportEnergy: 15, avgGrid: 0.2 };
    const [imp, std, eeg] = feedInEegStats(totals, cost, fmt, t);
    expect([imp!.key, std!.key, eeg!.key]).toEqual(["gridImport", "gridExport", "gridExportEeg"]);
    expect(imp!.number).toBe(2);
    expect(imp!.sub).toBe("ø 0.2/kWh");
    expect(std!.number).toBeCloseTo(1);
    expect(eeg!.label).toBe("t:energy.feedInEeg.revenue");
  });

  test("without a grid price the import shows empty, the revenue is still shown", () => {
    const [imp, std] = feedInEegStats(totals, undefined, fmt, t);
    expect(imp!.empty).toBe("t:energy.stat.noPrice");
    expect(std!.number).toBeCloseTo(1);
  });

  test("a revenue of 0 is hidden, the cost stays", () => {
    const zero = feedInSplitTotals([
      bucket({
        standard: 0,
        eeg: 0.22,
        standardRevenue: 0,
        eegRevenue: 0,
        standardPriced: 0,
        eegPriced: 0.22,
      }),
    ]);
    const cost = { import: 0.73, export: 0, importEnergy: 3, exportEnergy: 0.22, avgGrid: 0.247 };
    expect(feedInEegStats(zero, cost, fmt, t).map((s) => s.key)).toEqual(["gridImport"]);
    const half = feedInSplitTotals([
      bucket({ standard: 1, standardRevenue: 0.004, standardPriced: 1 }),
    ]);
    expect(feedInEegStats(half, cost, fmt, t).map((s) => s.key)).toEqual(["gridImport"]);
    const some = feedInSplitTotals([bucket({ eeg: 1, eegRevenue: 0.05, eegPriced: 1 })]);
    expect(feedInEegStats(some, cost, fmt, t).map((s) => s.key)).toEqual([
      "gridImport",
      "gridExportEeg",
    ]);
  });

  test("an export without a price shows empty", () => {
    const [, std] = feedInEegStats(
      feedInSplitTotals([bucket({ standard: 4, standardPriced: 0 })]),
      undefined,
      fmt,
      t
    );
    expect(std!.empty).toBe("t:energy.stat.noPrice");
  });
});

describe("loadFeedInSplit", () => {
  const from = new Date("2026-10-05T00:00:00Z");
  const to = new Date("2026-10-06T00:00:00Z");

  test("without an entity it is empty and asks nothing", async () => {
    vi.mocked(api.get).mockClear();
    expect(await loadFeedInSplit(from, to, "day", undefined)).toEqual([]);
    expect(api.get).not.toHaveBeenCalled();
  });

  test("with an entity it returns the split", async () => {
    vi.mocked(api.get).mockResolvedValueOnce({ data: split(1) });
    expect(await loadFeedInSplit(from, to, "day", "sensor.eeg")).toEqual(split(1));
  });

  test("a failing request is empty", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.mocked(api.get).mockRejectedValueOnce(new Error("x"));
    const onError = vi.fn();
    expect(await loadFeedInSplit(from, to, "day", "sensor.eeg", onError)).toEqual([]);
    expect(onError).toHaveBeenCalledOnce();
  });
});

describe("importEegSeries", () => {
  const grid: HistorySeries[] = [
    {
      title: "grid",
      group: "grid",
      data: [{ start, end, energy: 2, returnEnergy: 1 }],
    },
  ];

  test("without EEG import the grid series stay as they are", () => {
    expect(importEegSeries(grid, split(0))).toBe(grid);
    expect(importEegSeries(grid, [])).toBe(grid);
  });

  test("the EEG import is a series of its own in front, the grid is not touched", () => {
    const res = importEegSeries(grid, [bucket({ importEeg: 0.5 }), bucket({ start: end, end })]);
    expect(res).toHaveLength(2);
    expect(res[0]!.title).toBe("EEG");
    expect(res[0]!.group).toBe("grid");
    expect(res[0]!.color).toBeDefined();
    expect(res[0]!.data).toEqual([{ start, end, energy: 0.5, returnEnergy: 0 }]);
    expect(res[1]).toBe(grid[0]);
    expect(res[1]!.data[0]!.energy).toBe(2);
  });
});

describe("importEegLegends", () => {
  const list: Legend[] = [
    { label: "import", color: "a", value: "1" },
    { label: "export", color: "b", value: "2" },
    { label: "price", color: "c", value: "3" },
  ];

  test("adds the EEG after import and export", () => {
    const totals = feedInSplitTotals([bucket({ importEeg: 1.5 }), bucket({ importEeg: 1 })]);
    const res = importEegLegends(list, totals, t, (v) => `${v} kWh`);
    expect(res.map((l) => l.label)).toEqual([
      "import",
      "export",
      "t:energy.feedInEeg.eeg",
      "price",
    ]);
    expect(res[2]!.value).toBe("2.5 kWh");
    expect(list).toHaveLength(3);
  });

  test("without EEG import the list stays as it is", () => {
    const totals = feedInSplitTotals([bucket({})]);
    expect(importEegLegends(list, totals, t, String)).toBe(list);
  });
});

describe("withoutFeedInEeg", () => {
  test("leaves out both EEG counters", () => {
    const s = (title: string): HistorySeries => ({ title, group: "meter", data: [] });
    const res = withoutFeedInEeg([s("feedin-eeg"), s("import-eeg"), s("garage")]);
    expect(res.map((x) => x.title)).toEqual(["garage"]);
  });
});

describe("ownSeriesColors", () => {
  const s = (title: string, color?: string): HistorySeries => ({
    title,
    group: "grid",
    color,
    data: [],
  });
  const shade = (i: number, n: number) => `shade ${i}/${n}`;

  test("a series with its own color keeps it, the grid keeps the color of a single series", () => {
    expect(ownSeriesColors([s("EEG", "green"), s("grid")], "base", shade)).toEqual([
      "green",
      "base",
    ]);
  });

  test("the others are graded among themselves as upstream does", () => {
    expect(ownSeriesColors([s("EEG", "green"), s("a"), s("b")], "base", shade)).toEqual([
      "green",
      "shade 0/2",
      "shade 1/2",
    ]);
  });
});

describe("export tiles", () => {
  test("both revenue tiles select the export side", () => {
    expect(isExportKey("gridExport")).toBe(true);
    expect(isExportKey("gridExportEeg")).toBe(true);
    expect(isExportKey("gridImport")).toBe(false);
  });

  test("the EEG tile stands for export when the standard revenue is not shown", () => {
    const tile = (key: string) => ({ key, label: key });
    expect(
      feedInEegExportKey([tile("gridImport"), tile("gridExport"), tile("gridExportEeg")])
    ).toBe("gridExport");
    expect(feedInEegExportKey([tile("gridImport"), tile("gridExportEeg")])).toBe("gridExportEeg");
  });
});
