// Custom extension: the grid import that charged the home battery, see
// core/metrics/gridcharge_custom.go. The energy page splits the grid import into
// "grid" and "battery grid charging" (orange) in the overview and in the grid
// card; the backend takes the part from the flow attribution of the quarter hours.
// Without a battery or without grid charging nothing changes.
import api from "@/api";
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

const FALLBACK_ORANGE = "#ff9000";

// the orange of evcc's colors, readable on light and dark
export function gridChargeColor(): string {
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
// grid as a whole).
export async function loadGridCharge(
  from: Date,
  to: Date,
  aggregate: string
): Promise<GridChargeBucket[]> {
  try {
    return await fetchGridCharge(from, to, aggregate);
  } catch (e) {
    console.error("Failed to load grid charge", e);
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
// import: the grid import gives it up, the stack keeps its height. Unchanged without
// grid charging.
export function gridChargeOverview(
  flow: HistorySeries[],
  split: GridChargeSplit,
  title: string
): HistorySeries[] {
  const grid = flow[OVERVIEW_GRID_INDEX];
  if (!grid || !split.total) return flow;

  const part = new Map(split.slots.map((s) => [time(s.start), s.energy]));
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
  return [
    ...flow.slice(0, OVERVIEW_GRID_INDEX),
    reduced,
    ...flow.slice(OVERVIEW_GRID_INDEX + 1),
    charge,
  ];
}

// The grid card's series: the grid without the battery part, the battery part as a bar
// of its own. Unchanged without grid charging.
export function gridChargeSeries(
  split: GridChargeSplit,
  grid: HistorySeries[],
  title: string
): HistorySeries[] {
  if (!split.total) return grid;
  return [...split.grid, { title, group: "grid", color: gridChargeColor(), data: split.slots }];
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
  return [...list, { label: title, color: gridChargeColor(), value: fmtKWh(split.total) }];
}
