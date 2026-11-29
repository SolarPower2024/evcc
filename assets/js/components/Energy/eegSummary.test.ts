import { describe, expect, test } from "vite-plus/test";
import { eegRing, eegStats, eegSummaryOf, type EegSummary } from "./eegSummary";
import type { Flow, FlowCost, StatItem } from "./types";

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
    gridImport: 225,
    cost,
    t,
    fmtKWh: (v: number) => `${v} kWh`,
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
    expect(res.find((s) => s.key === "autarky")?.sub).toContain('"eeg":"60 kWh"');
    expect(res.find((s) => s.key === "autarky")?.sub).toContain('"grid":"225 kWh"');
    expect(res.find((s) => s.key === "co2")).toEqual({ key: "co2" });
  });

  test("no price: the savings stay empty", () => {
    const noPrice: StatItem[] = [{ key: "savings", empty: "x" }];
    expect(eegStats(noPrice, eeg, { ...ctx, cost: undefined })).toEqual(noPrice);
  });
});
