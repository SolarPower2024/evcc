<template>
	<StatRow :stats="stats" inline :selected="selected" @select="select" />
</template>

<script lang="ts">
import { defineComponent, type PropType } from "vue";
import StatRow from "./StatRow.vue";
import formatter from "@/mixins/formatter";
import colors from "@/colors";
import { CURRENCY } from "@/types/evcc";
import type { FlowCost, StatItem } from "./types";
import {
	feedInEegExportKey,
	feedInEegStats,
	isExportKey,
	type FeedInSplitTotals,
	type StatFormats,
} from "./feedInEeg"; // custom

// what came from and went to the grid, with cost and revenue when there is a tariff
export default defineComponent({
	name: "GridStats",
	components: { StatRow },
	mixins: [formatter],
	props: {
		importEnergy: { type: Number, default: 0 }, // kWh, metered
		exportEnergy: { type: Number, default: 0 },
		cost: { type: Object as PropType<FlowCost> },
		currency: { type: String as PropType<CURRENCY>, default: CURRENCY.EUR },
		// custom: export split by feed-in tariff, see feedInEeg.ts
		feedInEeg: { type: Object as PropType<FeedInSplitTotals | null>, default: null },
		// the direction the chart shows, set while it shows one of them only
		direction: String as PropType<"import" | "export">,
	},
	emits: ["update:direction"],
	computed: {
		// custom: number formats of this page for feedInEegStats
		statFormats(): StatFormats {
			return {
				money: (v) => this.fmtMoneyWithSymbol(v, this.currency),
				price: (v) => this.fmtPricePerKWh(v, this.currency),
			};
		},
		selected(): string | undefined {
			if (!this.direction) return undefined;
			if (this.direction !== "export") return "gridImport";
			return feedInEegExportKey(this.stats); // custom: see feedInEeg.ts
		},
		stats(): StatItem[] {
			// custom: see feedInEeg.ts
			if (this.feedInEeg)
				return feedInEegStats(this.feedInEeg, this.cost, this.statFormats, (key) =>
					this.$t(key)
				);
			const cost = this.cost;
			const stat = (key: "energy" | "returnEnergy", energy: number, money?: number) => ({
				key: key === "energy" ? "gridImport" : "gridExport",
				label: this.$t(`energy.direction.grid.${key}`),
				number: energy,
				format: (v: number) => this.fmtKWh(v),
				sub: money === undefined ? "" : this.fmtMoneyWithSymbol(money, this.currency),
			});
			// export first, the grid chart draws it above the baseline
			return [
				{
					...stat("returnEnergy", this.exportEnergy, cost?.export),
					// the yellow reads on dark only, on light the number keeps the text color
					accent: colors.dark ? "text-export" : undefined,
				},
				stat("energy", this.importEnergy, cost?.import),
			];
		},
	},
	methods: {
		select(key: string) {
			this.$emit("update:direction", isExportKey(key) ? "export" : "import"); // custom: see feedInEeg.ts
		},
	},
});
</script>
