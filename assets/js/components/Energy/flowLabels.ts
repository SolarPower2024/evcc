// Custom extension: the side margins of the sankey (FlowChart.vue) follow its
// widest label. evcc sets them fixed, which cut off a longer name such as the
// fork's "Hausverbrauch" on a phone. The margin never gets smaller than evcc's.

import { FONT_FAMILY } from "./echarts";

export interface LabelText {
  text: string;
  font: string; // css font shorthand, e.g. "bold 12px Montserrat, sans-serif"
}

// echarts puts the label 5 px from the node, plus a little air
export const LABEL_GAP = 8;

// margin for the fallback font, Montserrat runs about 15 % wider than Arial
const FALLBACK_FACTOR = 1.2;

type Measure = (text: string, font: string) => number;

let context: CanvasRenderingContext2D | null | undefined;

const canvasMeasure: Measure = (text, font) => {
  if (context === undefined) {
    try {
      context = document.createElement("canvas").getContext("2d");
    } catch {
      context = null;
    }
  }
  if (!context) return 0;
  context.font = font;
  const width = context.measureText(text).width;
  // before the web font has loaded the canvas measures the narrower fallback
  return document.fonts?.check(font) === false ? width * FALLBACK_FACTOR : width;
};

/** The margin that fits the widest of the texts, at least min. */
export function labelMargin(texts: LabelText[], min: number, measure: Measure = canvasMeasure) {
  const widest = Math.max(0, ...texts.map((t) => measure(t.text, t.font)));
  return widest > 0 ? Math.max(min, Math.ceil(widest) + LABEL_GAP) : min;
}

/** The margin for the labels of one side, in the fonts FlowChart.vue uses. */
export function flowMargin(
  labels: { label: string; value: string }[],
  compact: boolean,
  min: number,
  measure?: Measure
) {
  const name = `bold ${compact ? 12 : 14}px ${FONT_FAMILY}`;
  const value = `${compact ? 11 : 13}px ${FONT_FAMILY}`;
  const texts = labels.flatMap((l) => [
    ...l.label.split("\n").map((text) => ({ text, font: name })),
    { text: l.value, font: value },
  ]);
  return labelMargin(texts, min, measure);
}
