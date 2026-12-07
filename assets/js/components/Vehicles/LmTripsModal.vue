<template>
	<GenericModal
		:id="modalId"
		:title="$t('trips.modalTitle', { vehicle: state.vehicleTitle })"
		size="lg"
		data-testid="trips-modal"
		@open="visible = true"
		@closed="closed"
	>
		<TripsSettings
			v-if="visible && state.vehicleName"
			:vehicle-name="state.vehicleName"
			form-id-prefix="trips-modal"
		/>
	</GenericModal>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import GenericModal from "../Helper/GenericModal.vue";
import TripsSettings from "../ChargingPlans/TripsSettings.vue";
import { TRIPS_MODAL_ID, returnFromTripsModal, tripsModal } from "@/utils/lmTripsModal";

// Custom extension: the absences and trips of one vehicle in their own window, opened from the
// vehicle settings and the charging plan window, see core/lm/README.md (absences and trips)
export default defineComponent({
	name: "LmTripsModal",
	components: { GenericModal, TripsSettings },
	data() {
		return { visible: false, state: tripsModal, modalId: TRIPS_MODAL_ID };
	},
	methods: {
		closed(): void {
			this.visible = false;
			returnFromTripsModal();
		},
	},
});
</script>
