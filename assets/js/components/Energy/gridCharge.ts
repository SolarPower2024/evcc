// Custom extension: the grid import that charged the home battery, see
// core/metrics/gridcharge_custom.go. The energy page splits the grid import into
// "grid" and "battery grid charging" (orange) in the overview, the usage view, the
// flow diagram and in the grid card; the backend takes the part from the flow
// attribution of the quarter hours. Without a battery or without grid charging
// nothing changes.
import api from "@/api";
import { setAlpha } from "@/colors";
import { chartColorOf, tagChartColor } from "@/chartColors";
import type { HistorySeries, HistorySlot } from "./GroupChart.vue";
import type { Legend } from "../Sessions/types";

export interface GridChargeBucket {
  start: string;
  end: string;
  energy: number; // kWh, grid energy that went into the battery
}

export interface GridChargeSplit {
  grid: HistorySeries[]; // the grid series without the battery part
  slots: HistorySlot[]; // the battery part per bucket, in the buckets of the grid series
  total: number; // kWh
}

// position of the grid import in the overview's series, see flowSeries of Energy.vue
export const OVERVIEW_GRID_INDEX = 3;
// and of the battery charging above the line
export const OVERVIEW_BATTERY_INDEX = 1;

const FALLBACK_ORANGE = "#ff9000";

// the color set for it, else the orange of evcc's colors, readable on light and dark
export function gridChargeColor(): string {
  const own = chartColorOf("gridCharge");
  if (own) return own;
  const css = getComputedStyle(document.documentElement).getPropertyValue("--evcc-orange").trim();
  return css || FALLBACK_ORANGE;
}

export async function fetchGridCharge(
  from: Date,
  to: Date,
  aggregate: string
): Promise<GridChargeBucket[]> {
  const { data } = await api.get("gridcharge", {
    params: { from: from.toISOString(), to: to.toISOString(), aggregate },
  });
  return data || [];
}

// The battery part per bucket, empty when it cannot be read (the page then shows the
// grid as a whole and onError says so).
export async function loadGridCharge(
  from: Date,
  to: Date,
  aggregate: string,
  onError?: () => void
): Promise<GridChargeBucket[]> {
  try {
    return await fetchGridCharge(from, to, aggregate);
  } catch (e) {
    console.error("Failed to load grid charge", e);
    onError?.();
    return [];
  }
}

const time = (iso: string) => new Date(iso).getTime();

// Takes the battery part out of the grid import, bucket by bucket, never more than
// the import of the bucket. Several grid meters give it up in their order.
export function splitGridCharge(
  grid: HistorySeries[],
  charge: GridChargeBucket[]
): GridChargeSplit {
  const want = new Map(charge.filter((b) => b.energy > 0).map((b) => [time(b.start), b.energy]));
  if (!want.size) return { grid, slots: [], total: 0 };

  const left = new Map(want);
  const taken = new Map<number, HistorySlot>();
  const reduced = grid.map((s) => ({
    ...s,
    data: s.data.map((slot) => {
      const key = time(slot.start);
      const x = Math.min(left.get(key) || 0, slot.energy);
      if (!(x > 0)) return slot;
      left.set(key, (left.get(key) || 0) - x);
      const prev = taken.get(key);
      taken.set(key, {
        start: slot.start,
        end: slot.end,
        energy: (prev?.energy || 0) + x,
        returnEnergy: 0,
      });
      return { ...slot, energy: slot.energy - x };
    }),
  }));

  const slots = [...taken.values()].sort((a, b) => a.start.localeCompare(b.start));
  const total = slots.reduce((acc, s) => acc + s.energy, 0);
  if (!(total > 0)) return { grid, slots: [], total: 0 };
  return { grid: reduced, slots, total };
}

// The overview's series with the battery part as a series of its own below the grid
// import: the grid import gives it up, the stack keeps its height. The battery charging
// above the line gives up what the grid charged (batteryIn: the whole charge of a
// bucket), so charging plus grid charging never exceeds the charge. Unchanged without
// grid charging.
export function gridChargeOverview(
  flow: HistorySeries[],
  split: GridChargeSplit,
  title: string,
  batteryIn?: (start: string) => number
): HistorySeries[] {
  const grid = flow[OVERVIEW_GRID_INDEX];
  if (!grid || !split.total) return flow;

  const part = new Map(split.slots.map((s) => [time(s.start), s.energy]));
  const battery = flow[OVERVIEW_BATTERY_INDEX];
  const charging: HistorySeries | undefined =
    battery && batteryIn
      ? {
          ...battery,
          data: battery.data.map((slot) => ({
            ...slot,
            energy: Math.max(
              0,
              Math.min(slot.energy, batteryIn(slot.start) - (part.get(time(slot.start)) || 0))
            ),
          })),
        }
      : battery;
  const reduced: HistorySeries = {
    ...grid,
    data: grid.data.map((slot) => ({
      ...slot,
      returnEnergy: Math.max(0, slot.returnEnergy - (part.get(time(slot.start)) || 0)),
    })),
  };
  const charge: HistorySeries = {
    title,
    group: grid.group,
    color: gridChargeColor(),
    data: grid.data.map((slot) => ({
      start: slot.start,
      end: slot.end,
      energy: 0,
      returnEnergy: Math.min(slot.returnEnergy, part.get(time(slot.start)) || 0),
    })),
  };
  tagChartColor(charge, "gridCharge");
  const result = [
    ...flow.slice(0, OVERVIEW_GRID_INDEX),
    reduced,
    ...flow.slice(OVERVIEW_GRID_INDEX + 1),
    charge,
  ];
  if (charging) result[OVERVIEW_BATTERY_INDEX] = charging;
  return result;
}

// The usage view's series with the battery part as a series of its own right before
// the first battery. It is cut out of the batteries' bands, below the line first, then
// above, several batteries give it up in their order; per bucket never more than the
// batteries take in, so the height of the bars stays. Unchanged without grid charging.
export function gridChargeUsage(
  usage: HistorySeries[],
  split: GridChargeSplit,
  title: string,
  first: number,
  count: number
): HistorySeries[] {
  const lead = usage[first];
  if (!lead || !split.total || count < 1) return usage;

  const part = new Map(split.slots.map((s) => [time(s.start), s.energy]));
  const cut = usage.slice(first, first + count).map((s) => ({ ...s, data: [...s.data] }));
  const below: number[] = [];
  const above: number[] = [];
  lead.data.forEach((slot, i) => {
    let left = part.get(time(slot.start)) || 0;
    let down = 0;
    let up = 0;
    for (const side of ["returnEnergy", "energy"] as const) {
      for (const b of cut) {
        const cur = b.data[i]!;
        const x = Math.min(left, cur[side]);
        if (!(x > 0)) continue;
        left -= x;
        b.data[i] = { ...cur, [side]: cur[side] - x };
        if (side === "returnEnergy") down += x;
        else up += x;
      }
    }
    below.push(down);
    above.push(up);
  });
  if (![...below, ...above].some((x) => x > 0)) return usage;

  // an index of its own: the chart tells series apart by paletteIndex or position
  const paletteIndex = Math.max(...usage.map((s, i) => s.paletteIndex ?? i)) + 1;
  const charge: HistorySeries = {
    title,
    group: lead.group,
    color: gridChargeColor(),
    paletteIndex,
    data: lead.data.map((slot, i) => ({
      start: slot.start,
      end: slot.end,
      energy: above[i]!,
      returnEnergy: below[i]!,
    })),
  };
  tagChartColor(charge, "gridCharge");
  return [...usage.slice(0, first), charge, ...cut, ...usage.slice(first + count)];
}

// The sankey's color of the link from the grid to the battery and of its band in the
// battery node, empty for every other flow. alpha: the hex alpha of a link.
export function gridChargeFlowColor(from: string, to: string, alpha?: string): string {
  if (from !== "grid" || to !== "battery") return "";
  const color = gridChargeColor();
  return (alpha ? setAlpha(color, alpha) : color) || "";
}

// The grid card's series: the grid without the battery part, the battery part as a bar
// of its own. Unchanged without grid charging.
export function gridChargeSeries(
  split: GridChargeSplit,
  grid: HistorySeries[],
  title: string
): HistorySeries[] {
  if (!split.total) return grid;
  const charge: HistorySeries = {
    title,
    group: "grid",
    color: gridChargeColor(),
    data: split.slots,
  };
  return [...split.grid, tagChartColor(charge, "gridCharge")];
}

// The grid legend with the battery part after the grid import, in the color of its bar.
// Unchanged without grid charging.
export function gridChargeLegends(
  list: Legend[],
  split: GridChargeSplit,
  title: string,
  fmtKWh: (kWh: number) => string
): Legend[] {
  if (!split.total) return list;
  return [
    ...list,
    {
      label: title,
      color: gridChargeColor(),
      value: fmtKWh(split.total),
      chartColor: "gridCharge",
    },
  ];
}
