// Custom extension: the energy community (EEG) in the summary of the energy
// page, see core/site_eeg.go and core/metrics/eeg_summary_custom.go. The rings
// and the savings are converted from evcc's flows with what GET /api/eegsummary
// says. Without a complete pair every function returns what it was given.
import api from "@/api";
import colors from "@/colors";
import type { EegState } from "@/types/evcc-lm";
import { eegActive } from "@/utils/eeg";
import { sinkCost } from "./mix";
import type { Flow, FlowCost, StatItem } from "./types";
import type { HistorySeries } from "./GroupChart.vue";

export interface EegSummary {
  importHome: number; // kWh of the EEG import into the home
  importLoadpoint: number;
  importBattery: number;
  costDelta: number; // EEG import price instead of the feed-in price, money
  deltaEnergy: number;
  exportEeg: number; // kWh of the export that is EEG
  exportEegPv: number; // ... of it from pv, as the summary's export part counts
  exportStandard: number;
  eegRevenue: number;
  standardRevenue: number;
}

export interface RingPart {
  label: string;
  color: string;
  value: number;
  hidden?: boolean;
}

type Translate = (key: string, params?: Record<string, string>) => string;

// the colors of the energy community in the rings, light and dark
export function eegColor(): string {
  return colors.dark ? "#60A5FA" : "#2563EB";
}

const zero: EegSummary = {
  importHome: 0,
  importLoadpoint: 0,
  importBattery: 0,
  costDelta: 0,
  deltaEnergy: 0,
  exportEeg: 0,
  exportEegPv: 0,
  exportStandard: 0,
  eegRevenue: 0,
  standardRevenue: 0,
};

/** The summary of the period, without a request while no pair is complete. */
export async function loadEegSummary(
  from: Date,
  to: Date,
  eeg: EegState | undefined
): Promise<EegSummary | null> {
  if (!eegActive(eeg, "import") && !eegActive(eeg, "export")) return null;
  try {
    const res = await api.get("eegsummary", {
      params: { from: from.toISOString(), to: to.toISOString() },
    });
    return { ...zero, ...res.data };
  } catch (e) {
    console.error("Failed to load eeg summary", e);
    return null;
  }
}

/** What counts: a side without a complete pair is left out, null if none is left. */
export function eegSummaryOf(raw: EegSummary | null, eeg: EegState | undefined) {
  if (!raw) return null;
  const imp = eegActive(eeg, "import");
  const exp = eegActive(eeg, "export");
  if (!imp && !exp) return null;
  return {
    ...raw,
    ...(imp
      ? {}
      : { importHome: 0, importLoadpoint: 0, importBattery: 0, costDelta: 0, deltaEnergy: 0 }),
    ...(exp ? {} : { exportEeg: 0, exportEegPv: 0, exportStandard: 0 }),
    hasImport: imp,
    hasExport: exp,
  };
}

export type EegSummaryActive = NonNullable<ReturnType<typeof eegSummaryOf>>;

// EEG import into home and loadpoints: what is consumed
const used = (e: EegSummary) => e.importHome + e.importLoadpoint;

/**
 * Total and parts of a ring of the summary. The production ring (parts: used,
 * battery charge, export) shows the own pv only: the EEG import is no production
 * and the export is split into regular and EEG. The consumption ring (parts: pv,
 * battery, grid) gets the EEG import as a part of its own, out of the pv.
 */
export function eegRing(
  key: string,
  total: number,
  parts: RingPart[],
  eeg: EegSummaryActive | null | undefined,
  t: Translate
): { total: number; parts: RingPart[] } {
  if (!eeg || parts.length !== 3) return { total, parts };
  const color = eegColor();

  if (key === "production") {
    const [use, battery, exp] = parts;
    const standard = Math.max(0, exp.value - eeg.exportEegPv);
    const out: RingPart[] = [
      { ...use, value: Math.max(0, use.value - used(eeg)) },
      { ...battery, value: Math.max(0, battery.value - eeg.importBattery) },
      { ...exp, value: standard },
    ];
    if (eeg.hasExport) {
      out.push({
        label: t("energy.eegSummary.export"),
        color,
        value: Math.min(exp.value, eeg.exportEegPv),
      });
    }
    const imported = eeg.importHome + eeg.importLoadpoint + eeg.importBattery;
    return { total: Math.max(0, total - imported), parts: out };
  }

  if (key === "consumption" && eeg.hasImport) {
    const [pv, battery, grid] = parts;
    return {
      total,
      parts: [
        { ...pv, value: Math.max(0, pv.value - used(eeg)) },
        { label: t("energy.eegSummary.import"), color, value: used(eeg) },
        battery,
        grid,
      ],
    };
  }

  return { total, parts };
}

interface StatContext {
  flows: Flow[];
  gridImport: number; // kWh, metered
  cost?: FlowCost;
  t: Translate;
  fmtKWh: (v: number) => string;
  fmtPrice: (v: number) => string; // without unit
  fmtPriceUnit: (v: number) => string;
}

/**
 * The stats of the summary: the subline of the autarky says how much came from the
 * energy community, the savings count the EEG import at its own price.
 */
export function eegStats(
  list: StatItem[],
  eeg: EegSummaryActive | null | undefined,
  ctx: StatContext
): StatItem[] {
  if (!eeg || !eeg.hasImport) return list;

  return list.map((s) => {
    if (s.key === "autarky" && used(eeg) > 0) {
      return {
        ...s,
        sub: ctx.t("energy.eegSummary.fromEeg", {
          grid: ctx.fmtKWh(ctx.gridImport),
          eeg: ctx.fmtKWh(used(eeg)),
        }),
      };
    }
    if (s.key === "savings" && ctx.cost && s.number !== undefined) {
      const { cost, energy } = sinkCost(ctx.flows, "home", "loadpoint");
      const effective = energy ? (cost + eeg.costDelta) / energy : 0;
      return {
        ...s,
        number: s.number - eeg.costDelta,
        sub: ctx.t("energy.stat.versus", {
          value: ctx.fmtPrice(effective),
          reference: ctx.fmtPriceUnit(ctx.cost.avgGrid),
        }),
      };
    }
    return s;
  });
}

// the EEG part of the overview's series, found again for the legend
const overviewEeg = new WeakSet<HistorySeries>();

/**
 * The overview's self-consumption (first series) split into the own pv and the EEG
 * import (blue, as in the rings), right above it. Per bucket the EEG import counts at
 * most up to the self-consumption: the rest went into the battery and stays in its
 * band, as the summary's import into the battery. Unchanged without EEG import.
 */
export function eegOverview(
  flow: HistorySeries[],
  split: { start: string; importEeg: number }[],
  title: string
): HistorySeries[] {
  const self = flow[0];
  const part = new Map(split.map((b) => [new Date(b.start).getTime(), b.importEeg]));
  if (!self || ![...part.values()].some((v) => v > 0)) return flow;

  const take = (slot: { start: string; energy: number }) =>
    Math.max(0, Math.min(slot.energy, part.get(new Date(slot.start).getTime()) || 0));
  const eeg: HistorySeries = {
    title,
    group: self.group,
    color: eegColor(),
    data: self.data.map((slot) => ({
      start: slot.start,
      end: slot.end,
      energy: take(slot),
      returnEnergy: 0,
    })),
  };
  overviewEeg.add(eeg);
  const own: HistorySeries = {
    ...self,
    data: self.data.map((slot) => ({ ...slot, energy: slot.energy - take(slot) })),
  };
  return [own, eeg, ...flow.slice(1)];
}

/** The overview's series without the EEG part of eegOverview, and that part. */
export function eegOverviewPart(flow: HistorySeries[]): {
  flow: HistorySeries[];
  eeg?: HistorySeries;
} {
  return {
    flow: flow.filter((s) => !overviewEeg.has(s)),
    eeg: flow.find((s) => overviewEeg.has(s)),
  };
}
