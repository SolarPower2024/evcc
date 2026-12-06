// Custom extension: in the day view (15 minute bars) a feed-in below 25 Wh per slot
// is mostly meter timing and only clutters the bars. The overview counts it as
// self-use, the grid card leaves the bar out. Totals, revenue and the other views
// stay as they are.
import type { HistorySeries } from "./GroupChart.vue";

export const EXPORT_MIN = 0.025; // kWh per 15 minute slot

/** The export of a slot, 0 below EXPORT_MIN while on (day view). */
export function smallExport(
  get: (start: string) => number,
  on: boolean
): (start: string) => number {
  if (!on) return get;
  return (start) => {
    const v = get(start);
    return v < EXPORT_MIN ? 0 : v;
  };
}

/** The grid card's series without the small export bars while on (day view). */
export function smallExportSeries(series: HistorySeries[], on: boolean): HistorySeries[] {
  if (!on) return series;
  return series.map((s) =>
    s.data.some((d) => d.returnEnergy > 0 && d.returnEnergy < EXPORT_MIN)
      ? {
          ...s,
          data: s.data.map((d) =>
            d.returnEnergy > 0 && d.returnEnergy < EXPORT_MIN ? { ...d, returnEnergy: 0 } : d
          ),
        }
      : s
  );
}
