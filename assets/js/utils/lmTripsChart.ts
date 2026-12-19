// Custom extension: the absences and trips of a vehicle in the soc chart of the optimizer page,
// see components/Optimize/SocChart.vue and core/lm/README.md (absences and trips).

import type { LmTripDetail, LmTripsDetail } from "@/types/evcc-lm";

/**
 * The position of a time on the chart's boundary axis (slot i covers i - 0.5 to i + 0.5), held
 * at its ends. Bounds are the slot starts plus the end of the last slot.
 */
export function slotPosition(bounds: number[], time: number): number {
  const next = bounds.findIndex((b) => b > time);
  if (next === 0 || bounds.length < 2) return -0.5;
  if (next < 0) return bounds.length - 1.5;
  const from = bounds[next - 1] ?? 0;
  const to = bounds[next] ?? from;
  return next - 1.5 + (time - from) / (to - from);
}

/** The echarts mark area of the absences within the chart: a light band with its label. */
export function tripMarkArea(
  trips: LmTripsDetail | undefined,
  label: (t: LmTripDetail) => string,
  color: string,
  position: (time: number) => number
): Record<string, unknown> {
  const entries = (trips?.entries || [])
    .map((t) => ({
      name: label(t),
      from: position(new Date(t.depart).getTime()),
      to: position(new Date(t.return).getTime()),
    }))
    .filter((t) => t.to > t.from);
  if (!entries.length) return {};
  return {
    markArea: {
      silent: true,
      itemStyle: { color },
      label: { position: "insideTop", fontSize: 10, color: "inherit", opacity: 0.8 },
      data: entries.map((t) => [{ xAxis: t.from, name: t.name }, { xAxis: t.to }]),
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

/**
 * The soc of the vehicle with what its trips use: the optimizer does not know that the car uses
 * energy while it is away (its goals after a return are raised instead), so its line stays up.
 * Each entry takes its percent off, spread over the absence and kept after the return; not below 0.
 * Values are the soc at the bounds (slot starts plus the end of the last slot).
 */
export function socWithTrips(
  values: number[],
  bounds: number[],
  trips: LmTripsDetail | undefined
): number[] {
  const entries = (trips?.entries || []).filter((t) => t.percent > 0);
  if (!entries.length) return values;
  const spans = entries.map((t) => ({
    from: new Date(t.depart).getTime(),
    to: new Date(t.return).getTime(),
    percent: t.percent,
  }));
  const first = bounds[0] ?? 0;
  return values.map((soc, i) => {
    const time = bounds[i] ?? first;
    let used = 0;
    for (const s of spans) {
      if (s.from < first || time <= s.from) continue;
      const part = s.to > s.from ? Math.min(1, (time - s.from) / (s.to - s.from)) : 1;
      used += s.percent * part;
    }
    return Math.max(0, soc - used);
  });
}

/** The dashed line of the optimizer's own soc, without the trips, behind the line with them. */
export function socWithoutTripsSeries(
  values: number[],
  trips: LmTripsDetail | undefined,
  color: string
): Record<string, unknown>[] {
  if (!(trips?.entries || []).some((t) => t.percent > 0)) return [];
  return [
    {
      type: "line",
      xAxisIndex: 1,
      z: 2,
      data: values.map((v, i) => [i - 0.5, v]),
      symbol: "none",
      silent: true,
      lineStyle: { color, width: 1, type: "dashed" },
      tooltip: { show: false },
    },
  ];
}
