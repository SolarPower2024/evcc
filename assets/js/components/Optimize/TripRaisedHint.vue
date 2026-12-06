<template>
	<div v-if="raised > 0" class="text-muted small text-wrap" data-testid="trip-raised">
		{{ $t("trips.optimizer.raised", { energy: fmtWh(raised, undefined, true) }) }}
	</div>
</template>

<script lang="ts">
import { defineComponent, type PropType } from "vue";
import formatter from "@/mixins/formatter";
import type { LmTripsDetail } from "@/types/evcc-lm";

// the energy by which the goals of a vehicle after the return of a trip were raised for the
// optimizer, see core/lm/README.md (absences and trips)
export default defineComponent({
	name: "TripRaisedHint",
	mixins: [formatter],
	props: {
		trips: Object as PropType<LmTripsDetail>,
	},
	computed: {
		raised(): number {
			return this.trips?.raised || 0;
		},
	},
});
</script>
