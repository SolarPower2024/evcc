import { describe, expect, test } from "vite-plus/test";
import type { HistorySeries } from "./GroupChart.vue";
import { activeFocus, focusEntity, focusLegend, focusedSeries, toggleFocus } from "./overviewFocus";

const series = (title: string, paletteIndex?: number): HistorySeries => ({
  title,
  group: "meter",
  data: [],
  ...(paletteIndex === undefined ? {} : { paletteIndex }),
});

const home1 = series("Haus", 0);
const car = series("Wallbox", 1);
const home2 = series("Haus", 0);
const grid = series("Netz");
const usage = [home1, car, home2];

describe("overviewFocus", () => {
  test("the entity is the palette index, else the title", () => {
    expect(focusEntity(car)).toBe("1");
    expect(focusEntity(grid)).toBe("Netz");
  });

  test("nothing picked shows all", () => {
    expect(activeFocus(null, "v", usage)).toBeNull();
    expect(focusedSeries(usage, null)).toEqual(usage);
  });

  test("a picked entry shows all its series and nothing else", () => {
    const active = activeFocus({ key: "0", view: "v" }, "v", usage);
    expect(active).toBe("0");
    expect(focusedSeries(usage, active)).toEqual([home1, home2]);
  });

  test("another view or period shows all again", () => {
    expect(activeFocus({ key: "0", view: "v" }, "w", usage)).toBeNull();
  });

  test("an entry without a series in the view shows all", () => {
    expect(activeFocus({ key: "Netz", view: "v" }, "v", usage)).toBeNull();
  });

  test("legend entries are tappable, the others pale while one is picked", () => {
    expect(focusLegend(car, null)).toEqual({ focusable: true, focusKey: "1", dim: false });
    expect(focusLegend(car, "0").dim).toBe(true);
    expect(focusLegend(home1, "0").dim).toBe(false);
  });

  test("a tap on the picked entry shows all, on another one picks it", () => {
    expect(toggleFocus("0", "0", "v")).toBeNull();
    expect(toggleFocus("0", "1", "v")).toEqual({ key: "1", view: "v" });
    expect(toggleFocus(null, "1", "v")).toEqual({ key: "1", view: "v" });
  });
});
