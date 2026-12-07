<template>
	<PeakStatusModal />
	<LmTripsModal />
</template>

<script lang="ts">
import { defineComponent } from "vue";
import PeakStatusModal from "../Battery/PeakStatusModal.vue";
import LmTripsModal from "../Vehicles/LmTripsModal.vue";

// Custom extension: the fork's dialogs available on every page, opened from the
// "more" menu (MoreMenuItems.vue), the vehicle settings and the charging plan window
export default defineComponent({
	name: "LmGlobalModals",
	components: { PeakStatusModal, LmTripsModal },
});
</script>
