<template>
	<div v-if="limit" class="hint text-warning mb-3" data-testid="fast-peak-hint">
		{{ $t("lmoverview.fastPeakHint", { limit: fmtW(limit, POWER_UNIT.KW) }) }}
	</div>
</template>

<script lang="ts">
// Custom extension: a vehicle in fast mode lifts the grid import peak limit of the
// whole house, also while nothing charges. Same rule as fastLiftsPeak in
// core/site_peak_fast.go; gridPeakTarget would only follow with the next cycle.
import { defineComponent } from "vue";
import store from "@/store";
import formatter from "@/mixins/formatter";
import { CHARGE_MODE } from "@/types/evcc";

export default defineComponent({
	name: "FastPeakHint",
	mixins: [formatter],
	props: {
		mode: String,
		heating: Boolean,
		integratedDevice: Boolean,
	},
	computed: {
		/** the limit that fast mode lifts in W, 0 = none */
		limit(): number {
			const baseline = store.state?.gridPeakBaseline || 0;
			if (this.mode !== CHARGE_MODE.NOW || this.heating || this.integratedDevice || !baseline)
				return 0;
			return Math.max(baseline, store.state?.gridPeak || 0);
		},
	},
});
</script>

<style scoped>
.hint {
	font-size: 14px;
}
</style>
