import { afterEach, beforeEach, describe, expect, test, vi } from "vite-plus/test";
import api from "./api";
import store from "./store";
import colors from "./colors";
import {
  applyChartColors,
  chartColorMap,
  chartColorOf,
  forkGroupColor,
  installChartColors,
  saveChartColor,
} from "./chartColors";
import { chartDotColors, chartLegends, overviewChartColor } from "./mixins/chartColorLegend";
import { importEegLegends, importEegSeries } from "./components/Energy/feedInEeg";
import { gridChargeLegends, gridChargeSeries } from "./components/Energy/gridCharge";
import type { HistorySeries } from "./components/Energy/GroupChart.vue";
import { eegColor } from "./components/Energy/eegSummary";
import { gridChargeColor } from "./components/Energy/gridCharge";
import { OVERVIEW_VIEW } from "./components/Energy/types";
import { groupColor } from "./components/Energy/groups";
import type { Legend } from "./components/Sessions/types";

vi.mock("./api", () => ({ default: { get: vi.fn(), put: vi.fn() } }));

const root = () => document.documentElement.style;

beforeEach(() => {
  store.state.chartColors = [];
});
afterEach(() => {
  store.state.chartColors = [];
  applyChartColors({});
  vi.clearAllMocks();
});

describe("applyChartColors", () => {
  test("sets the css variables of evcc, one color for light and dark", () => {
    applyChartColors({ pv: "#112233", battery: "#223344", grid: "#334455", export: "#445566" });
    expect(root().getPropertyValue("--evcc-pv")).toBe("#112233");
    expect(root().getPropertyValue("--evcc-battery")).toBe("#223344");
    expect(root().getPropertyValue("--evcc-grid")).toBe("#334455");
    expect(root().getPropertyValue("--evcc-export")).toBe("#445566");
    expect(colors.grid).toBe("#334455");
    expect(colors.export).toBe("#445566");
  });

  test("an unset color is the standard again", () => {
    applyChartColors({ grid: "#334455" });
    applyChartColors({});
    expect(root().getPropertyValue("--evcc-grid")).toBe("");
  });

  test("the colors of the fork's own charts are no css variables", () => {
    applyChartColors({ gridCharge: "#010203", eeg: "#040506" });
    expect(root().cssText).not.toContain("#010203");
  });
});

describe("state", () => {
  test("the published list is read by key, empty colors do not count", () => {
    store.state.chartColors = [
      { key: "grid", color: "#334455" },
      { key: "eeg", color: "" },
    ];
    expect(chartColorMap()).toEqual({ grid: "#334455" });
    expect(chartColorOf("eeg")).toBe("");
  });

  test("installChartColors applies on arrival and on change", async () => {
    installChartColors();
    store.state.chartColors = [{ key: "grid", color: "#334455" }];
    await Promise.resolve();
    expect(root().getPropertyValue("--evcc-grid")).toBe("#334455");
    store.state.chartColors = [];
    await Promise.resolve();
    expect(root().getPropertyValue("--evcc-grid")).toBe("");
  });

  test("pv and battery follow it in groupColor, the other groups do not", () => {
    const before = groupColor("meter");
    store.state.chartColors = [
      { key: "pv", color: "#112233" },
      { key: "battery", color: "#223344" },
      { key: "grid", color: "#334455" },
    ];
    expect(forkGroupColor("pv")).toBe("#112233");
    expect(groupColor("pv")).toBe("#112233");
    expect(groupColor("battery")).toBe("#223344");
    expect(forkGroupColor("grid")).toBe("");
    expect(groupColor("meter")).toBe(before);
  });

  test("grid charging and the energy community take their color", () => {
    const standard = [gridChargeColor(), eegColor()];
    store.state.chartColors = [
      { key: "gridCharge", color: "#010203" },
      { key: "eeg", color: "#040506" },
    ];
    expect(gridChargeColor()).toBe("#010203");
    expect(eegColor()).toBe("#040506");
    store.state.chartColors = [];
    expect([gridChargeColor(), eegColor()]).toEqual(standard);
  });
});

describe("saveChartColor", () => {
  test("a chart color goes to its own route", async () => {
    expect(await saveChartColor("chart:grid", "#334455")).toBe(true);
    expect(api.put).toHaveBeenCalledWith("chartcolors", { key: "grid", color: "#334455" });
  });

  test("an empty color resets", async () => {
    await saveChartColor("chart:grid", "");
    expect(api.put).toHaveBeenCalledWith("chartcolors", { key: "grid", color: "" });
  });

  test("a device is left to evcc", async () => {
    expect(await saveChartColor("Wallbox", "#334455")).toBe(false);
    expect(api.put).not.toHaveBeenCalled();
  });
});

const series = (title: string): HistorySeries => ({ title, group: "meter", data: [] });

describe("overview legend", () => {
  const flow = ["self", "charge", "discharge", "import", "export", "gridCharge"].map(series);

  test("pv, battery, grid and export by their series, not by their color", () => {
    const key = (i: number) => overviewChartColor(flow[i]!, flow, OVERVIEW_VIEW.OVERVIEW);
    expect([0, 1, 2, 3, 4].map((i) => key(i).chartColor)).toEqual([
      "pv",
      "battery",
      "battery",
      "grid",
      "export",
    ]);
  });

  test("a series of the same color or title is not one of them", () => {
    const wallbox = { ...series("import"), color: "#000000" };
    expect(overviewChartColor(wallbox, flow, OVERVIEW_VIEW.OVERVIEW)).toEqual({});
  });

  test("the usage view has the tagged series of the fork only", () => {
    expect(overviewChartColor(flow[0]!, flow, OVERVIEW_VIEW.USAGE)).toEqual({});
    const [charge] = gridChargeSeries(
      { grid: [], slots: [{ start: "a", end: "b", energy: 1, returnEnergy: 0 }], total: 1 },
      [],
      "x"
    ).slice(-1);
    expect(overviewChartColor(charge!, flow, OVERVIEW_VIEW.USAGE)).toEqual({
      chartColor: "gridCharge",
    });
  });
});

describe("legends of the fork", () => {
  test("grid charging and EEG name their key", () => {
    const split = { grid: [], slots: [], total: 2 };
    const l = gridChargeLegends([], split, "x", (v) => String(v));
    expect(l[0]!.chartColor).toBe("gridCharge");
    const e = importEegLegends([{}, {}] as never, { importEeg: 1 } as never, (k) => k, String);
    expect(e[2]!.chartColor).toBe("eeg");
  });

  test("the EEG import in the grid card follows the setting", () => {
    const color = () => importEegSeries([], [{ importEeg: 1 }] as never)[0]!.color;
    const standard = color();
    store.state.chartColors = [{ key: "eeg", color: "#040506" }];
    expect(color()).toBe("#040506");
    expect(eegColor()).toBe("#040506");
    store.state.chartColors = [];
    expect(color()).toBe(standard);
  });
});

describe("chartLegends", () => {
  const legend = (over: Partial<Legend>): Legend => ({ label: "x", color: "", value: "", ...over });

  test("a legend with a key gets the id of its dot, the others stay", () => {
    const list = chartLegends([
      legend({ label: "grid", color: "#334455", chartColor: "grid" }),
      legend({ label: "wallbox", color: "#334455" }),
      legend({ label: "device", color: "#334455", id: "Device" }),
    ]);
    expect(list.map((l) => l.id)).toEqual(["chart:grid", undefined, "Device"]);
    expect(chartLegends(undefined)).toEqual([]);
  });

  test("the dots know the set colors by the ids, the devices stay", () => {
    store.state.chartColors = [{ key: "grid", color: "#334455" }];
    expect(chartDotColors({ Wallbox: "#111111" })).toEqual({
      Wallbox: "#111111",
      "chart:grid": "#334455",
    });
  });
});
