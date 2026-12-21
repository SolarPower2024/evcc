// Custom extension: export sold under two feed-in tariffs, see
// core/site_feedin_eeg.go. The energy page splits the grid revenue tiles
// into the standard feed-in tariff and the EEG part metered by a Home Assistant
// counter. Chart and legend stay as upstream. Without a counter nothing
// changes.
//
// Also the import from the energy community, see core/site_import_eeg.go: a
// Home Assistant counter shown as a green bar of its own and a legend entry in
// the grid chart, next to the grid import, never added to it.
import api from "@/api";
import { tagChartColor } from "@/chartColors";
import type { HistorySeries } from "./GroupChart.vue";
import type { Legend } from "../Sessions/types";
import type { FlowCost, StatItem } from "./types";
import { eegColor } from "./eegSummary";

export interface FeedInSplit {
  start: string;
  end: string;
  export: number; // kWh, grid meter
  eeg: number; // kWh, EEG counter
  standard: number; // kWh, export minus EEG
  eegRevenue: number;
  standardRevenue: number;
  eegPriced: number; // kWh with a known EEG price
  standardPriced: number;
  importEeg: number; // kWh, import from the energy community, display only
  importEegDirect: number; // ... of it to home and loadpoints
  importEegBattery: number; // ... into the battery
}

export type FeedInSplitTotals = Omit<FeedInSplit, "start" | "end">;

// titles of the EEG counters' own series, see metrics.FeedInEeg and metrics.ImportEeg
const EEG_COUNTERS = ["feedin-eeg", "import-eeg"];

// the EEG counters are shown in the grid card, not again among the meters
export function withoutFeedInEeg(meters: HistorySeries[]): HistorySeries[] {
  return meters.filter((s) => !EEG_COUNTERS.includes(s.title));
}

export async function fetchFeedInSplit(
  from: Date,
  to: Date,
  aggregate: string
): Promise<FeedInSplit[]> {
  const { data } = await api.get("feedinsplit", {
    params: { from: from.toISOString(), to: to.toISOString(), aggregate },
  });
  return data || [];
}

export function feedInSplitTotals(split: FeedInSplit[]): FeedInSplitTotals {
  const sum = (key: keyof FeedInSplitTotals) => split.reduce((acc, b) => acc + b[key], 0);
  return {
    export: sum("export"),
    eeg: sum("eeg"),
    standard: sum("standard"),
    eegRevenue: sum("eegRevenue"),
    standardRevenue: sum("standardRevenue"),
    eegPriced: sum("eegPriced"),
    standardPriced: sum("standardPriced"),
    importEeg: sum("importEeg"),
    importEegDirect: sum("importEegDirect"),
    importEegBattery: sum("importEegBattery"),
  };
}

export type Translate = (key: string) => string;

// number formats of the page, as the components own them
export interface StatFormats {
  money: (amount: number) => string; // with the currency symbol
  price: (perKWh: number) => string;
}

// Revenue per feed-in tariff, priced slot by slot on its own and so also shown
// without a grid price.
export function feedInEegStats(
  totals: FeedInSplitTotals,
  cost: FlowCost | undefined,
  fmt: StatFormats,
  t: Translate
): StatItem[] {
  const empty = t("energy.stat.noPrice");
  const money = (key: string, label: string, amount: number, energy: number): StatItem => ({
    key,
    label,
    number: amount,
    format: fmt.money,
    sub: energy ? `ø ${fmt.price(amount / energy)}` : "",
  });
  const revenue = (
    key: string,
    label: string,
    amount: number,
    energy: number,
    priced: number
  ): StatItem =>
    energy > 0 && !priced
      ? { key, label, empty }
      : { ...money(key, label, amount, priced), accent: "text-accent1" };
  const stats: StatItem[] = [
    cost
      ? money("gridImport", t("energy.grid.cost"), cost.import, cost.importEnergy)
      : { key: "gridImport", label: t("energy.grid.cost"), empty },
    revenue(
      "gridExport",
      t("energy.grid.revenue"),
      totals.standardRevenue,
      totals.standard,
      totals.standardPriced
    ),
    revenue(
      "gridExportEeg",
      t("energy.feedInEeg.revenue"),
      totals.eegRevenue,
      totals.eeg,
      totals.eegPriced
    ),
  ];
  // a revenue of 0 (rounded to the cent) is not shown; without a price the hint stays
  return stats.filter(
    (s) => s.key === "gridImport" || !!s.empty || Math.round((s.number || 0) * 100) !== 0
  );
}

// a tile of the export side: the standard revenue or the EEG revenue
export function isExportKey(key: string): boolean {
  return key === "gridExport" || key === "gridExportEeg";
}

// the tile that stands for the export side: the standard one, or the EEG one when
// the standard revenue is not shown
export function feedInEegExportKey(stats: StatItem[]): string {
  return stats.some((s) => s.key === "gridExport") ? "gridExport" : "gridExportEeg";
}

// the import from the energy community in its color, the one set for it or the blue of the
// energy community
export function importEegColor(): string {
  return eegColor();
}

// Colors of series where some have a color of their own: those keep it, the others
// are graded as upstream does among themselves, as if the others were not there.
export function ownSeriesColors(
  series: HistorySeries[],
  base: string,
  shade: (i: number, n: number) => string
): string[] {
  const n = series.filter((s) => !s.color).length;
  let i = 0;
  return series.map((s) => s.color || (n <= 1 ? base : shade(i++, n)));
}

// The grid series with the EEG import as a series of its own in front: a bar next to
// the grid import, not added to it, so no sum of the page changes. Unchanged
// without EEG import.
export function importEegSeries(grid: HistorySeries[], split: FeedInSplit[]): HistorySeries[] {
  const data = split
    .filter((b) => b.importEeg > 0)
    .map((b) => ({ start: b.start, end: b.end, energy: b.importEeg, returnEnergy: 0 }));
  if (!data.length) return grid;

  const eeg: HistorySeries = {
    title: "EEG",
    group: "grid",
    color: importEegColor(),
    data,
  };
  return [tagChartColor(eeg, "eeg"), ...grid];
}

// The grid legend with the EEG import after the import and the export, in the
// color of its bar. Unchanged without EEG import.
export function importEegLegends(
  list: Legend[],
  totals: FeedInSplitTotals,
  t: Translate,
  fmtKWh: (kWh: number) => string
): Legend[] {
  if (!(totals.importEeg > 0)) return list;
  const res = [...list];
  res.splice(2, 0, {
    label: t("energy.feedInEeg.eeg"),
    color: importEegColor(),
    value: fmtKWh(totals.importEeg),
    chartColor: "eeg",
  });
  return res;
}

// The split of the export and the EEG import for the period, empty without an EEG
// counter or when it cannot be read (the page then shows the grid as a whole and
// onError says so).
export async function loadFeedInSplit(
  from: Date,
  to: Date,
  aggregate: string,
  entity: string | undefined,
  onError?: () => void
): Promise<FeedInSplit[]> {
  if (!entity) return [];
  try {
    return await fetchFeedInSplit(from, to, aggregate);
  } catch (e) {
    console.error("Failed to load feed-in split", e);
    onError?.();
    return [];
  }
}
