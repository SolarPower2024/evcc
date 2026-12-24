<script lang="ts">
import PropertyZoneSummary from "./PropertyZoneSummary.vue";
import type { GridFeeZone } from "./GridFeeZoneForm.vue";
import { gridFeeAfterPct } from "@/utils/lmGridTariff";

// Custom extension: evcc's zone summary showing the value of a grid fee zone in
// place of its price
export default {
	name: "GridFeeZoneSummary",
	extends: PropertyZoneSummary,
	inject: { lmGridFee: { default: undefined } },
	computed: {
		formattedPrice(): string {
			const zone = this.zone as unknown as GridFeeZone;
			if (zone.value == null) return "—";
			if (zone.mode === "pct") {
				const fee = Number(this.lmGridFee);
				if (this.lmGridFee != null && !isNaN(fee)) {
					return this.$t("config.lmgridfee.pctResult", {
						fee: this.fmtPricePerKWh(fee, this.currency, true),
						value: zone.value,
						result: this.fmtPricePerKWh(
							gridFeeAfterPct(fee, zone.value),
							this.currency,
							true
						),
					});
				}
				return this.$t("config.lmgridfee.summaryPct", { value: zone.value });
			}
			return this.fmtPricePerKWh(zone.value, this.currency, true);
		},
	},
};
</script>
