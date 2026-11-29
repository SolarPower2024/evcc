<template>
	<p v-if="note" class="small text-muted mt-3 mb-0" data-testid="eeg-feedin-note">
		{{
			$t("eegFeedIn.note", {
				share: percent.eeg,
				rest: percent.rest,
				eeg: fmtPricePerKWh(note.eegPrice, currency, true),
				feedin: fmtPricePerKWh(note.feedInPrice, currency, true),
			})
		}}
	</p>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import formatter from "@/mixins/formatter";
import store from "@/store";
import { eegFeedInPercent } from "@/utils/eeg";

// Custom extension: one line on the optimizer page when the plan values the
// export as a blend of the EEG price and the feed-in tariff, see
// core/site_optimizer_eeg.go. Without a complete export pair nothing shows.
export default defineComponent({
	name: "EegFeedInNote",
	mixins: [formatter],
	computed: {
		note() {
			return store.state?.eegOptimizerFeedIn || null;
		},
		currency() {
			return store.state?.currency;
		},
		percent() {
			return eegFeedInPercent(this.note?.share ?? 0);
		},
	},
});
</script>
