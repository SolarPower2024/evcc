import { describe, expect, test } from "vite-plus/test";
import {
  gapFillAnswer,
  gapSeconds,
  hasBothDirections,
  isKnownGapGroup,
  loginMissing,
  sortGapGroups,
} from "./debugGapFill";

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

  test("a missing login is told before the request", () => {
    expect(loginMissing(false, false)).toBe(true);
    expect(loginMissing(true, false)).toBe(false);
    expect(loginMissing(false, true)).toBe(false);
  });

  test("a 200 is always a success", () => {
    expect(gapFillAnswer(200)).toBe("ok");
    expect(gapFillAnswer(204)).toBe("ok");
  });

  test("wrong password and errors", () => {
    expect(gapFillAnswer(401)).toBe("password");
    expect(gapFillAnswer(403)).toBe("password");
    expect(gapFillAnswer(400)).toBe("error");
    expect(gapFillAnswer(500)).toBe("error");
  });
});
