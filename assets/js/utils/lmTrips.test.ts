import { afterEach, beforeEach, describe, expect, test } from "vite-plus/test";
import { dateParts, fromParts, setTimeZone, timeKey } from "@/utils/time";
import {
  absenceBrackets,
  arrivalOptions,
  fromLocalInput,
  roundTimeToQuarter,
  isAbsent,
  isTripPlan,
  newTrip,
  plainTrip,
  planNumberLabel,
  roundToQuarter,
  toLocalInput,
  withWeekdays,
} from "./lmTrips";

describe("plan labels", () => {
  test("a trip plan has no number", () => {
    expect(isTripPlan(101)).toBe(true);
    expect(isTripPlan(100)).toBe(true);
    expect(isTripPlan(99)).toBe(false);
    expect(isTripPlan(undefined)).toBe(false);
    expect(planNumberLabel(101, "Trip")).toBe("Trip");
    expect(planNumberLabel(2, "Trip")).toBe("#2");
    expect(planNumberLabel(1, "Trip")).toBe("#1");
  });
});

describe("time inputs", () => {
  test("round trip through the local input, in the time zone of the instance", () => {
    setTimeZone("Europe/Vienna");
    const d = fromParts(2026, 11, 7, 7, 30);
    expect(toLocalInput(d)).toBe("2026-12-07T07:30");
    expect(fromLocalInput("2026-12-07T07:30")?.getTime()).toBe(d.getTime());
    expect(fromLocalInput("")).toBeNull();
    expect(fromLocalInput("nope")).toBeNull();
    // 06:30 UTC is 07:30 in Vienna
    expect(toLocalInput(new Date(Date.UTC(2026, 11, 7, 6, 30)))).toBe("2026-12-07T07:30");
    setTimeZone(undefined);
  });

  test("times of a repeating entry on the quarter hour", () => {
    expect(roundTimeToQuarter("07:37")).toBe("07:30");
    expect(roundTimeToQuarter("07:38")).toBe("07:45");
    expect(roundTimeToQuarter("7:07")).toBe("07:00");
    expect(roundTimeToQuarter("23:58")).toBe("23:45");
    expect(roundTimeToQuarter("08:15")).toBe("08:15");
    expect(roundTimeToQuarter("")).toBe("");
    expect(roundTimeToQuarter(undefined)).toBeUndefined();
  });

  test("15 minutes", () => {
    const d = roundToQuarter(new Date(2026, 11, 7, 7, 36, 0));
    expect(d.getMinutes()).toBe(30);
    expect(roundToQuarter(new Date(2026, 11, 7, 7, 38)).getMinutes()).toBe(45);
  });
});

describe("entries", () => {
  beforeEach(() => setTimeZone("Europe/Vienna"));
  afterEach(() => setTimeZone(undefined));
  const now = new Date(Date.UTC(2026, 11, 5, 11, 0));

  test("a new one is single, tomorrow, a round trip", () => {
    const t = newTrip(now);
    expect(t.weekdays).toBeUndefined();
    expect(t.active).toBe(true);
    expect(t.roundTrip).toBe(true);
    expect(dateParts(new Date(t.start!)).day).toBe(6);
    expect(timeKey(new Date(t.start!))).toBe("07:30");
    expect(timeKey(new Date(t.end!))).toBe("17:30");
  });

  test("saved without what it comes to", () => {
    const t = { ...newTrip(now), id: 3, km: 50, arrivalSoc: 30, skipDate: "2026-12-07" };
    const view = { need: 40, needKnown: true, reserve: 30, goal: 70, skipped: true };
    const next = { next: { start: t.start!, end: t.end! }, nextDepart: t.start };
    expect(plainTrip({ ...t, ...view, ...next })).toEqual(t);
  });

  test("weekdays make it repeating and none make it single again", () => {
    const single = newTrip(now);
    const weekly = withWeekdays(single, [1, 2, 3], now);
    expect(weekly.weekdays).toEqual([1, 2, 3]);
    expect(weekly.time).toBe("07:30");
    expect(weekly.endTime).toBe("17:30");
    expect(weekly.start).toBeUndefined();

    const back = withWeekdays(weekly, [], now);
    expect(back.weekdays).toEqual([]);
    expect(back.time).toBeUndefined();
    expect(dateParts(new Date(back.start!)).day).toBe(6);
  });

  test("arrival options start at the default", () => {
    const o = arrivalOptions();
    expect(o[0]).toBe(0);
    expect(o[1]).toBe(5);
    expect(o[o.length - 1]).toBe(95);
  });
});

describe("absences in the chart", () => {
  const windows = [{ start: "2026-12-07T06:30:00Z", end: "2026-12-07T16:30:00Z" }];

  test("a slot inside is absent, the ones next to it are not", () => {
    const q = (h: number, m: number) => new Date(Date.UTC(2026, 11, 7, h, m));
    expect(isAbsent(q(6, 15), q(6, 30), windows)).toBe(false);
    expect(isAbsent(q(6, 30), q(6, 45), windows)).toBe(true);
    expect(isAbsent(q(16, 15), q(16, 30), windows)).toBe(true);
    expect(isAbsent(q(16, 30), q(16, 45), windows)).toBe(false);
    expect(isAbsent(q(9, 0), q(9, 15), [])).toBe(false);
  });

  test("brackets are offsets in hours and cut at the ends of the chart", () => {
    const start = new Date("2026-12-07T04:30:00Z");
    const [b] = absenceBrackets(windows, start, 48);
    expect(b!.from).toBe(2);
    expect(b!.to).toBe(12);

    const [cut] = absenceBrackets(windows, new Date("2026-12-07T10:30:00Z"), 4);
    expect(cut!.from).toBe(0);
    expect(cut!.to).toBe(4);

    expect(absenceBrackets(windows, new Date("2026-12-08T00:00:00Z"), 24)).toEqual([]);
    expect(absenceBrackets(windows, new Date("2026-12-06T00:00:00Z"), 24)).toEqual([]);
  });
});
