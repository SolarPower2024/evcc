<template>
	<div
		v-for="(b, index) in brackets"
		:key="index"
		class="absence-bracket"
		:style="{ left: `${(b.from / 0.25) * 8}px`, width: `${((b.to - b.from) / 0.25) * 8}px` }"
		data-testid="absence-bracket"
	>
		<span class="absence-label text-nowrap">{{ label(b) }}</span>
	</div>
</template>

<script lang="ts">
import { defineComponent, type PropType } from "vue";
import formatter from "@/mixins/formatter";
import { absenceBrackets, type AbsenceBracket } from "@/utils/lmTrips";
import type { Slot } from "@/types/evcc";
import type { LmTripWindow } from "@/types/evcc-lm";

// the absences of the vehicle over the bars of a tariff chart: a bracket with its time, the
// bars of the absence red (the bars of charging stay green), see core/lm/README.md (absences and trips)
export default defineComponent({
	name: "TariffAbsences",
	mixins: [formatter],
	props: {
		slots: { type: Array as PropType<Slot[]>, default: () => [] },
		windows: { type: Array as PropType<LmTripWindow[]>, default: () => [] },
	},
	computed: {
		brackets(): AbsenceBracket[] {
			const first = this.slots[0];
			if (!first) return [];
			return absenceBrackets(this.windows, first.start, this.slots.length / 4);
		},
	},
	methods: {
		label(b: AbsenceBracket): string {
			const range = `${this.fmtHourMinute(b.start)} – ${this.fmtHourMinute(b.end)}`;
			return this.$t("trips.away", { time: range });
		},
	},
});
</script>

<style>
/* global: the bars and the chart belong to TariffChart */
.root .chart.chart--absences {
	height: 172px;
	padding-top: 22px;
}
.chart .slot.absent:not(.active):not(.warning) .slot-bar {
	background: var(--bs-danger);
}
.chart .slot.absent:not(.active):not(.warning) .slot-label {
	color: var(--bs-danger);
}
/* the label inside the chart's padding (the chart scrolls sideways and cuts what is above it),
   from the start of the bracket so a short one at the edge is not cut either */
.absence-bracket {
	position: absolute;
	top: 10px;
	height: 10px;
	border: 1px solid var(--evcc-gray);
	border-bottom: none;
	pointer-events: none;
	display: flex;
	justify-content: flex-start;
}
.absence-label {
	position: relative;
	top: -0.6em;
	margin-left: 0.25rem;
	padding: 0 0.3rem;
	height: 1.2em;
	line-height: 1.2em;
	font-size: 0.75rem;
	color: var(--evcc-gray);
	background: var(--evcc-box);
}
</style>
