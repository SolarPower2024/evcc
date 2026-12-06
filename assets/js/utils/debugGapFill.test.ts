import { describe, expect, test } from "vite-plus/test";
import { gapSeconds, hasBothDirections, isKnownGapGroup, sortGapGroups } from "./debugGapFill";

const g = (group: string) => ({ group, energy: 1, returnEnergy: 0 });

describe("debugGapFill", () => {
  test("groups in the order of the preview, unknown ones last", () => {
    const sorted = sortGapGroups(["home", "zeta", "pv", "alpha", "grid", "battery"].map(g));
    expect(sorted.map((x) => x.group)).toEqual(["grid", "pv", "battery", "home", "alpha", "zeta"]);
  });

  test("two directions for grid and battery only", () => {
    expect(hasBothDirections("grid")).toBe(true);
    expect(hasBothDirections("battery")).toBe(true);
    expect(hasBothDirections("pv")).toBe(false);
    expect(hasBothDirections("home")).toBe(false);
  });

  test("known groups", () => {
    expect(isKnownGapGroup("loadpoint")).toBe(true);
    expect(isKnownGapGroup("heater")).toBe(false);
  });

  test("length of a gap", () => {
    expect(gapSeconds(1)).toBe(900);
    expect(gapSeconds(8)).toBe(7200);
  });
});
