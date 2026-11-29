<template>
	<PeakShavingModal />
	<BatteryConfigModal />
	<LmPrioritiesModal />
	<LmShedGuardModal />
	<LmAdvancedModal />
	<LmProfilesModal />
	<EegModal />
	<DebugModal />
</template>

<script lang="ts">
import { defineComponent } from "vue";
import PeakShavingModal from "./PeakShavingModal.vue";
import BatteryConfigModal from "./BatteryConfigModal.vue";
import LmPrioritiesModal from "./LmPrioritiesModal.vue";
import LmShedGuardModal from "./LmShedGuardModal.vue";
import LmAdvancedModal from "./LmAdvancedModal.vue";
import LmProfilesModal from "./LmProfilesModal.vue";
import EegModal from "./EegModal.vue";
import DebugModal from "./DebugModal.vue";

// Custom extension: the dialogs of the load management details section, the
// energy community (EEG) and the debug area, mounted once on the config page, see core/lm/README.md
export default defineComponent({
	name: "LmConfigModals",
	components: {
		PeakShavingModal,
		BatteryConfigModal,
		LmPrioritiesModal,
		LmShedGuardModal,
		LmAdvancedModal,
		LmProfilesModal,
		EegModal,
		DebugModal,
	},
});
</script>
