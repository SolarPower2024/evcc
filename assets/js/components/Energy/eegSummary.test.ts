import { describe, expect, test } from "vite-plus/test";
import {
  eegOverview,
  eegOverviewPart,
  eegSankeyFlows,
  eegSankeyTotals,
  EEG_SOURCE,
  eegRing,
  eegStats,
  eegSummaryOf,
  type EegSummary,
} from "./eegSummary";
import type { HistorySeries } from "./GroupChart.vue";
import type { ChartFlow, Flow, FlowCost, StatItem } from "./types";

const t = (key: string, params?: Record<string, string>) =>
  params ? `${key}:${JSON.stringify(params)}` : key;

const raw: EegSummary = {
  importHome: 60,
  importLoadpoint: 0,
  importBattery: 0,
  costDelta: 1.8,
  deltaEnergy: 60,
  exportEeg: 30,
  exportEegPv: 30,
  exportStandard: 20,
  eegRevenue: 2.4,
  standardRevenue: 2.2,
};

const both = {
  importEntity: "sensor.i",
  importPrice: 0.14,
  exportEntity: "sensor.e",
  exportPrice: 0.08,
};

// the example of the concept: pv 240 of which 60 EEG, export 50 of which 30 EEG
const flows: Flow[] = [
  { from: "pv", to: "home", energy: 190, cost: 190 * 0.11, pricedEnergy: 190 },
  { from: "battery", to: "home", energy: 5, cost: 5 * 0.11, pricedEnergy: 5 },
  { from: "pv", to: "export", energy: 50 },
];
const cost: FlowCost = { import: 0, export: 5.5, importEnergy: 0, exportEnergy: 50, avgGrid: 0.3 };

const production = () => [
  { label: "use", color: "g", value: 190 },
  { label: "battery", color: "b", value: 0, hidden: true },
  { label: "export", color: "y", value: 50 },
];
const consumption = () => [
  { label: "pv", color: "g", value: 190 },
  { label: "battery", color: "b", value: 5 },
  { label: "grid", color: "r", value: 0 },
];

describe("eegSummaryOf", () => {
  test("a side without a complete pair is left out", () => {
    expect(eegSummaryOf(null, both)).toBeNull();
    expect(eegSummaryOf(raw, undefined)).toBeNull();
    expect(
      eegSummaryOf(raw, {
        importEntity: "sensor.i",
        importPrice: null,
        exportEntity: "",
        exportPrice: null,
      })
    ).toBeNull();

    const exportOnly = eegSummaryOf(raw, { ...both, importPrice: null });
    expect(exportOnly?.importHome).toBe(0);
    expect(exportOnly?.costDelta).toBe(0);
    expect(exportOnly?.exportEeg).toBe(30);
    expect(exportOnly?.hasImport).toBe(false);
  });
});

describe("eegRing", () => {
  const eeg = eegSummaryOf(raw, both)!;

  test("without EEG nothing changes", () => {
    const parts = production();
    expect(eegRing("production", 240, parts, null, t)).toEqual({ total: 240, parts });
    expect(eegRing("consumption", 195, consumption(), undefined, t).parts).toEqual(consumption());
  });

  test("production: own pv, export split", () => {
    const { total, parts } = eegRing("production", 240, production(), eeg, t);
    expect(total).toBe(180);
    expect(parts.map((p) => [p.label, p.value])).toEqual([
      ["use", 130],
      ["battery", 0],
      ["export", 20],
      ["energy.eegSummary.export", 30],
    ]);
  });

  test("consumption: the EEG import out of the pv", () => {
    const { total, parts } = eegRing("consumption", 195, consumption(), eeg, t);
    expect(total).toBe(195);
    expect(parts.map((p) => [p.label, p.value])).toEqual([
      ["pv", 130],
      ["energy.eegSummary.import", 60],
      ["battery", 5],
      ["grid", 0],
    ]);
  });

  test("export only: the consumption ring stays", () => {
    const only = eegSummaryOf(raw, { ...both, importPrice: null })!;
    expect(eegRing("consumption", 195, consumption(), only, t).parts).toEqual(consumption());
    const { total, parts } = eegRing("production", 240, production(), only, t);
    expect(total).toBe(240);
    expect(parts[0].value).toBe(190);
    expect(parts.at(-1)?.value).toBe(30);
  });

  test("the import part never goes below 0", () => {
    const big = eegSummaryOf({ ...raw, importHome: 500 }, both)!;
    expect(eegRing("consumption", 195, consumption(), big, t).parts[0].value).toBe(0);
  });
});

describe("eegStats", () => {
  const eeg = eegSummaryOf(raw, both)!;
  // evcc's own savings: 0.3 * 195 - 21.45
  const savings = 0.3 * 195 - 190 * 0.11 - 5 * 0.11;
  const list = (): StatItem[] => [
    { key: "autarky", number: 100, sub: "evcc" },
    { key: "savings", number: savings, sub: "evcc" },
    { key: "co2" },
  ];
  const ctx = {
    flows,
    cost,
    t,
    fmtPrice: (v: number) => v.toFixed(3),
    fmtPriceUnit: (v: number) => `${v.toFixed(3)} /kWh`,
  };

  test("without EEG import the list stays", () => {
    const l = list();
    expect(eegStats(l, null, ctx)).toBe(l);
    const exportOnly = eegSummaryOf(raw, { ...both, importPrice: null })!;
    expect(eegStats(l, exportOnly, ctx)).toBe(l);
  });

  test("savings of the concept: 37.05 becomes 35.25", () => {
    expect(savings).toBeCloseTo(37.05, 9);
    const res = eegStats(list(), eeg, ctx);
    expect(res.find((s) => s.key === "savings")?.number).toBeCloseTo(35.25, 9);
    // 21.45 + 1.8 over 195 kWh
    expect(res.find((s) => s.key === "savings")?.sub).toContain('"value":"0.119"');
    // evcc's own subline, grid only
    expect(res.find((s) => s.key === "autarky")).toEqual(list()[0]);
    expect(res.find((s) => s.key === "co2")).toEqual({ key: "co2" });
  });

  test("no price: the savings stay empty", () => {
    const noPrice: StatItem[] = [{ key: "savings", empty: "x" }];
    expect(eegStats(noPrice, eeg, { ...ctx, cost: undefined })).toEqual(noPrice);
  });
});

describe("eegOverview", () => {
  const a = "2026-06-01T00:00:00+02:00";
  const b = "2026-06-01T01:00:00+02:00";
  const c = "2026-06-01T02:00:00+02:00";
  const series = (title: string, up: number[], down = [0, 0]): HistorySeries => ({
    title,
    group: "meter",
    color: "x",
    data: [
      { start: a, end: b, energy: up[0]!, returnEnergy: down[0]! },
      { start: b, end: c, energy: up[1]!, returnEnergy: down[1]! },
    ],
  });
  const flow = () => [
    series("self", [2, 1]),
    series("charge", [1, 0]),
    series("grid", [0, 0], [1, 3]),
  ];

  test("without EEG import nothing changes", () => {
    const f = flow();
    expect(eegOverview(f, [], "EEG")).toBe(f);
    expect(eegOverview(f, [{ start: a, importEegDirect: 0, importEegBattery: 0 }], "EEG")).toBe(f);
  });

  test("the EEG import comes out of self-consumption and charging, at most all of it", () => {
    // the bucket start as the feed-in split sends it, another notation of the same time
    const res = eegOverview(
      flow(),
      [
        { start: "2026-05-31T22:00:00Z", importEegDirect: 0.5, importEegBattery: 0.75 },
        { start: b, importEegDirect: 4, importEegBattery: 2 },
      ],
      "EEG"
    );
    expect(res.map((s) => s.title)).toEqual(["self", "EEG", "charge", "grid"]);
    expect(res[0]!.data.map((d) => d.energy)).toEqual([1.5, 0]);
    expect(res[1]!.data.map((d) => d.energy)).toEqual([1.25, 1]);
    expect(res[1]!.data.map((d) => d.returnEnergy)).toEqual([0, 0]);
    // the stack keeps its height
    expect(res[2]!.data.map((d) => d.energy)).toEqual([0.25, 0]);
    const height = (s: HistorySeries[], i: number) =>
      s.reduce((acc, x) => acc + x.data[i]!.energy, 0);
    expect(height(res, 0)).toBe(height(flow(), 0));
    expect(height(res, 1)).toBe(height(flow(), 1));
    expect(res[3]).toEqual(flow()[2]);
  });

  test("the legend finds the part again", () => {
    const res = eegOverview(flow(), [{ start: a, importEegDirect: 1, importEegBattery: 0 }], "EEG");
    const { flow: rest, eeg } = eegOverviewPart(res);
    expect(eeg?.title).toBe("EEG");
    expect(rest.map((s) => s.title)).toEqual(["self", "charge", "grid"]);
    expect(eegOverviewPart(flow()).eeg).toBeUndefined();
  });
});

describe("eegSankeyFlows", () => {
  const flows = (): ChartFlow[] => [
    { from: "pv", to: "home", energy: 100 },
    { from: "pv", to: "charging", energy: 30 },
    { from: "pv", to: "heating", energy: 10 },
    { from: "pv", to: "battery", energy: 5 },
    { from: "pv", to: "export", energy: 50 },
    { from: "grid", to: "home", energy: 20 },
  ];
  const eeg = eegSummaryOf(
    { ...raw, importHome: 60, importLoadpoint: 20, importBattery: 8 },
    both
  )!;
  const of = (list: ChartFlow[], from: string, to: string) =>
    list.find((f) => f.from === from && f.to === to)?.energy;

  test("without EEG import nothing changes", () => {
    const f = flows();
    expect(eegSankeyFlows(f, null)).toBe(f);
    expect(eegSankeyFlows(f, eegSummaryOf(raw, { ...both, importPrice: null }))).toBe(f);
  });

  test("the EEG import comes out of the pv links", () => {
    const res = eegSankeyFlows(flows(), eeg);
    expect(of(res, EEG_SOURCE, "home")).toBe(60);
    expect(of(res, "pv", "home")).toBe(40);
    // loadpoints in the share of their pv: 30:10
    expect(of(res, EEG_SOURCE, "charging")).toBe(15);
    expect(of(res, EEG_SOURCE, "heating")).toBe(5);
    // at most the pv link: the battery had 5 of pv
    expect(of(res, EEG_SOURCE, "battery")).toBe(5);
    expect(of(res, "pv", "battery")).toBeUndefined();
    // the export is never EEG import, grid stays
    expect(of(res, "pv", "export")).toBe(50);
    expect(of(res, EEG_SOURCE, "export")).toBeUndefined();
    expect(of(res, "grid", "home")).toBe(20);
    // the energy stays
    const sum = (l: ChartFlow[]) => l.reduce((a, f) => a + f.energy, 0);
    expect(sum(res)).toBe(sum(flows()));
  });

  test("the pv node gives up what moved", () => {
    const res = eegSankeyFlows(flows(), eeg);
    expect(eegSankeyTotals({ "from-pv": 200, "to-home": 120 }, res)).toEqual({
      "from-pv": 115,
      [`from-${EEG_SOURCE}`]: 85,
      "to-home": 120,
    });
    const t = { "from-pv": 200 };
    expect(eegSankeyTotals(t, flows())).toBe(t);
  });
});
