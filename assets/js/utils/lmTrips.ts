// Custom extension: absences and trips of a vehicle, see components/ChargingPlans/TripsSettings.vue
// and core/lm/README.md (absences and trips).

import type { LmTrip, LmTripSource, LmTripView, LmTripWindow } from "@/types/evcc-lm";
import { dateParts, dayKey, fromKeys, fromParts, timeKey } from "@/utils/time";

export const OCCASIONS = ["work", "shopping", "leisure", "trip", "other"] as const;
export const SOURCES: LmTripSource[] = ["sessions", "range", "fixed"];

const QUARTER = 15 * 60 * 1000;

/** Plan ids of the entries start here, evcc's own are 1 and 2 and up. */
export const TRIP_PLAN_BASE = 100;

export function isTripPlan(id?: number): boolean {
  return (id ?? 0) >= TRIP_PLAN_BASE;
}

/** The label of a plan next to its number: a trip has no number. */
export function planNumberLabel(id: number, trip: string): string {
  return isTripPlan(id) ? trip : `#${id}`;
}

export function roundToQuarter(date: Date): Date {
  return new Date(Math.round(date.getTime() / QUARTER) * QUARTER);
}

/** A time "hh:mm" on the quarter hour; "24:00" does not exist, 23:53 becomes 23:45. */
export function roundTimeToQuarter(value?: string): string | undefined {
  const m = /^(\d{1,2}):(\d{2})$/.exec(value || "");
  if (!m) return value;
  const minutes = Math.min(23 * 60 + 45, Math.round((Number(m[1]) * 60 + Number(m[2])) / 15) * 15);
  return `${pad(Math.floor(minutes / 60))}:${pad(minutes % 60)}`;
}

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

/** The value of a datetime-local input, in the time zone of the instance. */
export function toLocalInput(date: Date): string {
  return `${dayKey(date)}T${timeKey(date)}`;
}

/** The date of a datetime-local input, null if it is empty or wrong. */
export function fromLocalInput(value: string): Date | null {
  const [day = "", time] = value.split("T");
  const d = fromKeys(day, time);
  return value && !Number.isNaN(d.getTime()) ? d : null;
}

/** A new entry: once, tomorrow 07:30 to 17:30, a round trip. */
export function newTrip(now: Date): LmTrip {
  const { year, month, day } = dateParts(now);
  const start = fromParts(year, month, day + 1, 7, 30);
  const end = fromParts(year, month, day + 1, 17, 30);
  return {
    id: 0,
    occasion: "work",
    active: true,
    start: start.toISOString(),
    end: end.toISOString(),
    roundTrip: true,
  };
}

/** The entry as saved, without what it comes to. */
export function plainTrip(trip: LmTripView): LmTrip {
  const { need, needKnown, reserve, goal, next, nextDepart, skipped, ...rest } = trip;
  void [need, needKnown, reserve, goal, next, nextDepart, skipped];
  return rest;
}

/** The entry as it becomes repeating (weekdays chosen) or single (none). */
export function withWeekdays(trip: LmTrip, weekdays: number[], now: Date): LmTrip {
  if (weekdays.length === 0) {
    const fresh = newTrip(now);
    return {
      ...trip,
      weekdays: [],
      time: undefined,
      endTime: undefined,
      start: fresh.start,
      end: fresh.end,
    };
  }
  return {
    ...trip,
    weekdays,
    start: undefined,
    end: undefined,
    time: trip.time || "07:30",
    endTime: trip.endTime || "17:30",
  };
}

/** Is the slot from start to end within an absence? */
export function isAbsent(start: Date, end: Date, windows: LmTripWindow[]): boolean {
  return windows.some(
    (w) =>
      new Date(w.start).getTime() < end.getTime() && new Date(w.end).getTime() > start.getTime()
  );
}

export interface AbsenceBracket {
  from: number; // offset of the first slot in hours from the chart's first slot
  to: number;
  start: Date;
  end: Date;
}

/** The absences within the chart as offsets in hours from its first slot, cut at its ends. */
export function absenceBrackets(
  windows: LmTripWindow[],
  chartStart: Date,
  hours: number
): AbsenceBracket[] {
  const t0 = chartStart.getTime();
  const t1 = t0 + hours * 3600 * 1000;
  return windows
    .map((w) => ({ start: new Date(w.start), end: new Date(w.end) }))
    .filter((w) => w.end.getTime() > t0 && w.start.getTime() < t1)
    .map((w) => ({
      from: (Math.max(w.start.getTime(), t0) - t0) / 3600000,
      to: (Math.min(w.end.getTime(), t1) - t0) / 3600000,
      start: w.start,
      end: w.end,
    }));
}

/** The soc options of "arrive with at least": 0 is the default, then 5 to 95 in steps of 5. */
export function arrivalOptions(): number[] {
  return [0, ...Array.from({ length: 19 }, (_, i) => 5 + i * 5)];
}

/** The percent options of a trip entered directly, 5 to 100. */
export function percentOptions(): number[] {
  return Array.from({ length: 20 }, (_, i) => 5 + i * 5);
}
