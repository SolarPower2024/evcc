import { watch } from "vue";
import api from "./api";
import { updateCssColors } from "./colors";
import store from "./store";
import type { ChartColorKey } from "./types/evcc-lm";

// custom: the colors of the fixed chart colors (sun, battery, grid, feed-in, battery
// grid charging, energy community import), set with the color dots of the energy page.
// One color for light and dark, none is the standard. evcc's own colors take them
// through the css variables, see core/lm/README.md, touch points

export const CHART_COLOR_KEYS: ChartColorKey[] = [
  "pv",
  "battery",
  "grid",
  "export",
  "gridCharge",
  "eeg",
];

// a dot of the legend carries the key behind this in its title, DeviceColorDot saves it here
export const CHART_COLOR_PREFIX = "chart:";

// the css variables of evcc a color replaces
const CSS_VARS: Partial<Record<ChartColorKey, string[]>> = {
  pv: ["--evcc-pv"],
  battery: ["--evcc-battery"],
  grid: ["--evcc-grid"],
  export: ["--evcc-export"],
};

// the set colors by key
export function chartColorMap(): Partial<Record<ChartColorKey, string>> {
  const m: Partial<Record<ChartColorKey, string>> = {};
  for (const { key, color } of store.state.chartColors ?? []) {
    if (color) m[key] = color;
  }
  return m;
}

// the set color of a key, empty for the standard
export function chartColorOf(key: ChartColorKey): string {
  return chartColorMap()[key] || "";
}

// the colors on the css variables of the page, the unset ones are the standard again
export function applyChartColors(
  map: Partial<Record<ChartColorKey, string>>,
  style: CSSStyleDeclaration = document.documentElement.style
) {
  for (const [key, vars] of Object.entries(CSS_VARS) as [ChartColorKey, string[]][]) {
    for (const v of vars) {
      if (map[key]) style.setProperty(v, map[key]);
      else style.removeProperty(v);
    }
  }
  updateCssColors();
}

// applies the colors when the state brings or changes them
export function installChartColors() {
  watch(
    () => JSON.stringify(store.state.chartColors ?? []),
    () => applyChartColors(chartColorMap()),
    { immediate: true }
  );
}

// the color of the groups whose color evcc does not take from the css variable of the key
export function forkGroupColor(group: string): string {
  return group === "pv" || group === "battery" ? chartColorOf(group) : "";
}

// a color dot with this title is one of ours; true when it was handled here. A failed
// save is logged like evcc does for a device: the state does not change, so the picker
// goes on showing the stored color
export async function saveChartColor(title: string, color: string): Promise<boolean> {
  if (!title.startsWith(CHART_COLOR_PREFIX)) return false;
  try {
    await api.put("chartcolors", { key: title.slice(CHART_COLOR_PREFIX.length), color });
  } catch (e) {
    console.error("set chart color failed", e);
  }
  return true;
}

// the series that stand for a fixed color, set where the fork builds them
const tagged = new WeakMap<object, ChartColorKey>();

export function tagChartColor<T extends object>(series: T, key: ChartColorKey): T {
  tagged.set(series, key);
  return series;
}

export function taggedChartColor(series: object): ChartColorKey | undefined {
  return tagged.get(series);
}
