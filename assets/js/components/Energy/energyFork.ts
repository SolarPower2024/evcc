import { defineComponent } from "vue";
import store from "@/store";
import { eegActive } from "@/utils/eeg";
import type { Legend } from "../Sessions/types";
import type { HistorySeries } from "./GroupChart.vue";
import {
  feedInSplitTotals,
  importEegSeries,
  loadFeedInSplit,
  type FeedInSplit,
  type FeedInSplitTotals,
} from "./feedInEeg";
import {
  gridChargeSeries,
  loadGridCharge,
  splitGridCharge,
  type GridChargeBucket,
  type GridChargeSplit,
} from "./gridCharge";
import { smallExportSeries } from "./smallExport";
import { activeFocus, focusedSeries, toggleFocus, type OverviewFocus } from "./overviewFocus";
import { loadEegSummary, eegSummaryOf, type EegSummary } from "./eegSummary";
import { overviewChartColor } from "@/mixins/chartColorLegend";

// custom: the fork's state of the energy page (views/Energy.vue) in one place, so the
// page itself keeps only short calls; see core/lm/README.md, touch points

// what this mixin reads from the page
interface EnergyPage {
  stackSeries: HistorySeries[];
  stackLegends: Legend[];
  overview: string;
  shownKey: string;
  gridSeries: HistorySeries[];
  gridDaily: HistorySeries | null;
  isDay: boolean;
  fetchKey: string;
}

// a request of the page: its key and range
export interface ForkRequest {
  key: string;
  from: Date;
  to: Date;
  aggregate: string;
}

const page = (vm: unknown) => vm as EnergyPage;

export default defineComponent({
  data() {
    return {
      overviewFocus: null as OverviewFocus | null, // see overviewFocus.ts
      feedInSplit: [] as FeedInSplit[], // see feedInEeg.ts
      eegSummary: null as EegSummary | null, // see eegSummary.ts
      gridCharge: [] as GridChargeBucket[], // see gridCharge.ts
      forkRequest: null as ForkRequest | null, // the last request, for a reload
      forkLoadFailed: false, // a request of the fork failed: the page says so
    };
  },
  computed: {
    // a tapped legend entry alone in the overview, see overviewFocus.ts
    overviewFocusView(): string {
      return `${page(this).overview}|${page(this).shownKey}`;
    },
    overviewActive(): string | null {
      return activeFocus(this.overviewFocus, this.overviewFocusView, page(this).stackSeries);
    },
    overviewShown(): HistorySeries[] {
      return focusedSeries(page(this).stackSeries, this.overviewActive);
    },
    overviewFocusLabel(): string {
      return page(this).stackLegends.find((l) => l.focusKey === this.overviewActive)?.label || "";
    },
    // export split by feed-in tariff, see feedInEeg.ts
    feedInEeg(): FeedInSplitTotals | null {
      if (!this.feedInSplit.length || !eegActive(store.state.eeg, "export")) return null;
      return feedInSplitTotals(this.feedInSplit);
    },
    // changes with the EEG setting, see eegSummary.ts; not with the live battery price,
    // the history keeps the price stored per slot
    eegKey(): string {
      const e = store.state.eeg;
      if (!e) return "null";
      return JSON.stringify([
        e.importEntity,
        e.importPrice,
        e.exportEntity,
        e.exportPrice,
        e.batteryPriceEntity,
      ]);
    },
    // the energy community in the summary, see eegSummary.ts
    eegSummaryActive() {
      return eegSummaryOf(this.eegSummary, store.state.eeg);
    },
    // the EEG import as a bar of its own, only while its counter is set
    importEegSplit(): FeedInSplit[] {
      return store.state.eeg?.importEntity ? this.feedInSplit : [];
    },
    // the battery part of the import in orange, see gridCharge.ts
    gridChargeSplit(): GridChargeSplit {
      return splitGridCharge(page(this).gridSeries, this.gridCharge);
    },
    // the calendar view of the grid card stays as it is
    gridChargeCard(): GridChargeSplit {
      const p = page(this);
      return p.gridDaily ? { grid: p.gridSeries, slots: [], total: 0 } : this.gridChargeSplit;
    },
    // the grid chart: battery part, EEG import, no small export bars in the day view
    gridChartSeries(): HistorySeries[] {
      const grid = gridChargeSeries(
        this.gridChargeSplit,
        page(this).gridSeries,
        this.$t("energy.gridCharge.battery")
      );
      return smallExportSeries(importEegSeries(grid, this.importEegSplit), page(this).isDay);
    },
  },
  watch: {
    // the state arrives after a direct call, or the setting changes: load again
    eegKey() {
      if (this.forkRequest) this.loadFeedInSplit(this.forkRequest);
    },
  },
  methods: {
    // the color dot of an overview legend entry, see chartColors.ts
    overviewChartColor(s: HistorySeries, flow: (HistorySeries | undefined)[]) {
      return overviewChartColor(s, flow, page(this).overview);
    },
    pickOverviewLegend(legend: Legend) {
      const key = String(legend.focusKey);
      this.overviewFocus = toggleFocus(this.overviewActive, key, this.overviewFocusView);
    },
    // a new period: drop what belongs to the last one and load the fork's data
    loadFork(req: ForkRequest) {
      this.forkRequest = req;
      this.eegSummary = null;
      this.feedInSplit = [];
      this.gridCharge = [];
      this.forkLoadFailed = false;
      this.loadFeedInSplit(req);
      this.loadGridCharge(req);
    },
    // a failed request of the period on screen
    forkFailed(req: ForkRequest) {
      return () => {
        if (req.key === page(this).fetchKey) this.forkLoadFailed = true;
      };
    },
    // the battery part of the grid import, see gridCharge.ts
    async loadGridCharge(req: ForkRequest) {
      const charge = await loadGridCharge(req.from, req.to, req.aggregate, this.forkFailed(req));
      if (req.key === page(this).fetchKey) this.gridCharge = charge;
    },
    // export split by feed-in tariff, only with an EEG counter, and the EEG summary
    // both at once, the EEG import of the flow chart does not wait for the split
    async loadFeedInSplit(req: ForkRequest) {
      const eeg = store.state.eeg;
      const current = () => req.key === page(this).fetchKey;
      await Promise.all([
        loadFeedInSplit(
          req.from,
          req.to,
          req.aggregate,
          eeg?.exportEntity || eeg?.importEntity,
          this.forkFailed(req)
        ).then((split) => {
          if (current()) this.feedInSplit = split;
        }),
        loadEegSummary(req.from, req.to, eeg, this.forkFailed(req)).then((summary) => {
          if (current()) this.eegSummary = summary;
        }),
      ]);
    },
  },
});
