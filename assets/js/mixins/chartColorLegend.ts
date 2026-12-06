import { defineComponent } from "vue";
import { CHART_COLOR_PREFIX, chartColorMap, taggedChartColor } from "@/chartColors";
import { OVERVIEW_VIEW } from "../components/Energy/types";
import type { HistorySeries } from "../components/Energy/GroupChart.vue";
import type { Legend } from "../components/Sessions/types";
import type { DeviceColors } from "@/types/evcc";
import type { ChartColorKey } from "@/types/evcc-lm";

// custom: the legend entries of the fixed chart colors (Legend.chartColor) get a color
// dot that opens the color picker of that color, see chartColors.ts

// the key of an entry of the overview legend, by its series: the flow view's pv, battery
// and grid series by position, the series of the fork by their tag. Devices and the house
// have none, the usage view has the fork's series only.
export function overviewChartColor(
  s: HistorySeries,
  flow: (HistorySeries | undefined)[],
  overview: string
): { chartColor?: ChartColorKey } {
  const tag = taggedChartColor(s);
  if (tag) return { chartColor: tag };
  if (overview === OVERVIEW_VIEW.USAGE) return {};
  const [self, charge, discharge, gridImport, gridExport] = flow;
  const keys: [HistorySeries | undefined, ChartColorKey][] = [
    [self, "pv"],
    [charge, "battery"],
    [discharge, "battery"],
    [gridImport, "grid"],
    [gridExport, "export"],
  ];
  const key = keys.find(([x]) => x && x === s)?.[1];
  return key ? { chartColor: key } : {};
}

// the legends with the id of the dot of their fixed color
export function chartLegends(legends: Legend[] | undefined): Legend[] {
  return (legends ?? []).map((l) =>
    l.chartColor && !l.id ? { ...l, id: CHART_COLOR_PREFIX + l.chartColor } : l
  );
}

// the device colors and the set chart colors, by the ids of chartLegends
export function chartDotColors(deviceColors: DeviceColors): DeviceColors {
  const m = { ...deviceColors };
  for (const [key, color] of Object.entries(chartColorMap())) m[CHART_COLOR_PREFIX + key] = color;
  return m;
}

// mixed into LegendList
export default defineComponent({
  computed: {
    legendItems(): Legend[] {
      return chartLegends((this as unknown as { legends?: Legend[] }).legends);
    },
    dotColors(): DeviceColors {
      return chartDotColors((this as unknown as { deviceColors: DeviceColors }).deviceColors);
    },
  },
});
