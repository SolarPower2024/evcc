// Custom extension: a tap on an entry of the overview's legend shows that entry
// alone, like the loadpoint and consumer cards do. The chart's axis follows what is
// shown, so small bars next to a large one (a car charging) become readable. A tap
// on the same entry, another view or another period shows all again.
import type { HistorySeries } from "./GroupChart.vue";
import type { Legend } from "../Sessions/types";

export interface OverviewFocus {
  key: string;
  // the view and period the entry was picked in
  view: string;
}

/** One legend entry: the usage stack carries consumption as two series of one entity. */
export const focusEntity = (s: HistorySeries): string => String(s.paletteIndex ?? s.title);

/** The picked entry while its view is shown and it has a series there, else null. */
export function activeFocus(
  focus: OverviewFocus | null,
  view: string,
  series: HistorySeries[]
): string | null {
  if (!focus || focus.view !== view) return null;
  return series.some((s) => focusEntity(s) === focus.key) ? focus.key : null;
}

/** The series the chart shows: all, or those of the picked entry. */
export function focusedSeries(series: HistorySeries[], active: string | null): HistorySeries[] {
  return active === null ? series : series.filter((s) => focusEntity(s) === active);
}

/** A legend entry's focus fields: tappable, pale while another entry is picked. */
export function focusLegend(
  s: HistorySeries,
  active: string | null
): Pick<Legend, "focusable" | "focusKey" | "dim"> {
  const key = focusEntity(s);
  return { focusable: true, focusKey: key, dim: active !== null && active !== key };
}

/** A tap on the picked entry shows all again, a tap on another picks that one. */
export function toggleFocus(
  active: string | null,
  key: string,
  view: string
): OverviewFocus | null {
  return active === key ? null : { key, view };
}
