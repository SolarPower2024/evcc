import { describe, expect, test } from "vite-plus/test";
import {
  slotPosition,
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
    expect(
      tripMarkArea(
        undefined,
        () => "",
        "#ccc",
        (t) => t
      )
    ).toEqual({});
    expect(
      tripMarkArea(
        { entries: [] },
        () => "",
        "#ccc",
        (t) => t
      )
    ).toEqual({});
  });

  test("a band per entry from the departure to the return", () => {
    const res = tripMarkArea(
      trips,
      (t) => t.occasion,
      "#ccc",
      (t) => t
    ) as any;
    expect(res.markArea.data).toHaveLength(2);
    expect(res.markArea.data[0][0].xAxis).toBe(new Date("2026-12-07T06:30:00Z").getTime());
    expect(res.markArea.data[0][1].xAxis).toBe(new Date("2026-12-07T16:30:00Z").getTime());
    expect(res.markArea.data[0][0].name).toBe("work");
    expect(res.markArea.silent).toBe(true);
  });

  test("a band outside the chart is left out", () => {
    const res = tripMarkArea(
      trips,
      () => "",
      "#ccc",
      () => 3.5
    ) as any;
    expect(res.markArea).toBeUndefined();
  });

  test("position on the axis of the slots, held at the ends", () => {
    const bounds = [0, 100, 200, 400]; // three slots, the last twice as long
    expect(slotPosition(bounds, -5)).toBe(-0.5);
    expect(slotPosition(bounds, 0)).toBe(-0.5);
    expect(slotPosition(bounds, 50)).toBe(0);
    expect(slotPosition(bounds, 100)).toBe(0.5);
    expect(slotPosition(bounds, 300)).toBe(2);
    expect(slotPosition(bounds, 400)).toBe(2.5);
    expect(slotPosition(bounds, 999)).toBe(2.5);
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
  const bounds = [
    h("2026-12-07T00:00:00Z"),
    h("2026-12-07T06:30:00Z"),
    h("2026-12-07T11:30:00Z"),
    h("2026-12-07T16:30:00Z"),
    h("2026-12-08T00:00:00Z"),
  ];
  const values = [70, 70, 70, 70, 70];

  test("no entries: the line as it is", () => {
    expect(socWithTrips(values, bounds, undefined)).toBe(values);
    expect(socWithoutTripsSeries(values, undefined, "#ccc")).toEqual([]);
  });

  test("the percent is taken off over the absence and stays after the return", () => {
    const soc = socWithTrips(values, bounds, trips);
    expect(soc).toEqual([70, 70, 61.5, 53, 53]);
    expect(socWithoutTripsSeries(values, trips, "#ccc")).toHaveLength(1);
  });

  test("an entry that began before the line counts nowhere, never below 0", () => {
    const early = { entries: [{ ...trips.entries[0]!, depart: "2026-12-06T23:00:00Z" }] };
    expect(socWithTrips(values, bounds, early)).toEqual([70, 70, 70, 70, 70]);
    const much = { entries: [{ ...trips.entries[0]!, percent: 90 }] };
    expect(socWithTrips(values, bounds, much).at(-1)).toBe(0);
  });
});
