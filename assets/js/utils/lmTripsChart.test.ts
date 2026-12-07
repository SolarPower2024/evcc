import { describe, expect, test } from "vite-plus/test";
import {
  socWithTrips,
  socWithoutTripsSeries,
  tripAtGoal,
  tripMarkArea,
  tripRows,
} from "./lmTripsChart";

const trips = {
  entries: [
    {
      occasion: "work" as const,
      depart: "2026-12-07T06:30:00Z",
      return: "2026-12-07T16:30:00Z",
      km: 50,
      percent: 17,
      reserve: 20,
      goal: 37,
    },
    {
      occasion: "other" as const,
      depart: "2026-12-08T06:30:00Z",
      return: "2026-12-08T16:30:00Z",
      percent: 0,
      reserve: 20,
      goal: 0,
    },
  ],
  raised: 14000,
};

describe("trips in the soc chart", () => {
  test("no entries, no band", () => {
    expect(tripMarkArea(undefined, () => "", "#ccc")).toEqual({});
    expect(tripMarkArea({ entries: [] }, () => "", "#ccc")).toEqual({});
  });

  test("a band per entry from the departure to the return", () => {
    const res = tripMarkArea(trips, (t) => t.occasion, "#ccc") as any;
    expect(res.markArea.data).toHaveLength(2);
    expect(res.markArea.data[0][0].xAxis).toBe(new Date("2026-12-07T06:30:00Z").getTime());
    expect(res.markArea.data[0][1].xAxis).toBe(new Date("2026-12-07T16:30:00Z").getTime());
    expect(res.markArea.data[0][0].name).toBe("work");
    expect(res.markArea.silent).toBe(true);
  });

  test("the goal at a departure is the trip's, one without a goal is not", () => {
    const at = new Date("2026-12-07T06:30:00Z").getTime();
    expect(tripAtGoal(trips, at)?.goal).toBe(37);
    expect(tripAtGoal(trips, at + 1)).toBeUndefined();
    expect(tripAtGoal(trips, new Date("2026-12-08T06:30:00Z").getTime())).toBeUndefined();
    expect(tripAtGoal(undefined, at)).toBeUndefined();
  });

  test("rows for the tooltip", () => {
    const names = { distance: "Distance", need: "Trip", reserve: "Reserve" };
    const rows = tripRows(
      trips.entries[0]!,
      names,
      (v) => `${v} %`,
      (km) => `${km} km`
    );
    expect(rows).toEqual([
      { name: "Distance", values: ["50 km"] },
      { name: "Trip", values: ["17 %"] },
      { name: "Reserve", values: ["20 %"] },
    ]);
    const percentOnly = tripRows(
      trips.entries[1]!,
      names,
      (v) => `${v} %`,
      (km) => `${km} km`
    );
    expect(percentOnly.map((r) => r.name)).toEqual(["Trip", "Reserve"]);
  });
});

describe("soc with the trips", () => {
  const h = (iso: string) => new Date(iso).getTime();
  const series: [number, number][] = [
    [h("2026-12-07T00:00:00Z"), 70],
    [h("2026-12-07T06:30:00Z"), 70],
    [h("2026-12-07T11:30:00Z"), 70],
    [h("2026-12-07T16:30:00Z"), 70],
    [h("2026-12-08T00:00:00Z"), 70],
  ];

  test("no entries: the line as it is", () => {
    expect(socWithTrips(series, undefined)).toBe(series);
    expect(socWithoutTripsSeries(series, undefined, "#ccc")).toEqual([]);
  });

  test("the percent is taken off over the absence and stays after the return", () => {
    const soc = socWithTrips(series, trips).map(([, v]) => v);
    expect(soc).toEqual([70, 70, 61.5, 53, 53]);
    expect(socWithoutTripsSeries(series, trips, "#ccc")).toHaveLength(1);
  });

  test("an entry that began before the line counts nowhere, never below 0", () => {
    const early = { entries: [{ ...trips.entries[0]!, depart: "2026-12-06T23:00:00Z" }] };
    expect(socWithTrips(series, early).map(([, v]) => v)).toEqual([70, 70, 70, 70, 70]);
    const much = { entries: [{ ...trips.entries[0]!, percent: 90 }] };
    expect(socWithTrips(series, much).at(-1)?.[1]).toBe(0);
  });
});
