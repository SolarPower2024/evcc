import { describe, expect, it } from "vite-plus/test";
import { LABEL_GAP, flowMargin, labelMargin } from "./flowLabels";

// 7 px per character in bold, 6 otherwise
const measure = (text: string, font: string) => text.length * (font.startsWith("bold") ? 7 : 6);

describe("labelMargin", () => {
  it("keeps the minimum for short labels", () => {
    expect(labelMargin([{ text: "Laden", font: "bold 12px x" }], 96, measure)).toBe(96);
  });

  it("widens for a long label", () => {
    const texts = [
      { text: "Hausverbrauch", font: "bold 12px x" },
      { text: "3.306 kWh", font: "11px x" },
    ];
    expect(labelMargin(texts, 84, measure)).toBe(13 * 7 + LABEL_GAP);
  });

  it("keeps the minimum without a measurement", () => {
    expect(labelMargin([{ text: "Hausverbrauch", font: "bold 12px x" }], 96, () => 0)).toBe(96);
    expect(labelMargin([], 96, measure)).toBe(96);
  });
});

describe("flowMargin", () => {
  it("measures names in bold and values plain, line by line", () => {
    const fonts: string[] = [];
    const m = (text: string, font: string) => {
      fonts.push(font);
      return measure(text, font);
    };
    const labels = [{ label: "Haus\nverbrauch", value: "3.306 kWh" }];
    expect(flowMargin(labels, true, 50, m)).toBe(9 * 7 + LABEL_GAP);
    expect(fonts).toHaveLength(3);
    expect(fonts[0]).toMatch(/^bold 12px /);
    expect(fonts[2]).toMatch(/^11px /);
  });
});
