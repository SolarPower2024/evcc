// Custom extension: the absences and trips of a vehicle in the soc chart of the optimizer page,
// see components/Optimize/SocChart.vue and core/lm/README.md (absences and trips).

import type { LmTripDetail, LmTripsDetail } from "@/types/evcc-lm";

/** The echarts mark area of the absences: a light band with its label. */
export function tripMarkArea(
  trips: LmTripsDetail | undefined,
  label: (t: LmTripDetail) => string,
  color: string
): Record<string, unknown> {
  const entries = trips?.entries || [];
  if (!entries.length) return {};
  return {
    markArea: {
      silent: true,
      itemStyle: { color },
      label: { position: "insideTop", fontSize: 10, color: "inherit", opacity: 0.8 },
      data: entries.map((t) => [
        { xAxis: new Date(t.depart).getTime(), name: label(t) },
        { xAxis: new Date(t.return).getTime() },
      ]),
    },
  };
}

/** The entry whose departure is the goal at time, if any. */
export function tripAtGoal(
  trips: LmTripsDetail | undefined,
  time: number
): LmTripDetail | undefined {
  return trips?.entries.find((t) => t.goal > 0 && new Date(t.depart).getTime() === time);
}

export interface TripRow {
  name: string;
  values: string[];
}

/** The rows a trip adds to the tooltip of its goal: the distance, the percent it takes and the reserve. */
export function tripRows(
  t: LmTripDetail,
  names: { distance: string; need: string; reserve: string },
  fmtPercent: (v: number) => string,
  fmtDistance: (km: number) => string
): TripRow[] {
  const rows: TripRow[] = [];
  if (t.km) rows.push({ name: names.distance, values: [fmtDistance(t.km)] });
  rows.push({ name: names.need, values: [fmtPercent(t.percent)] });
  rows.push({ name: names.reserve, values: [fmtPercent(t.reserve)] });
  return rows;
}
