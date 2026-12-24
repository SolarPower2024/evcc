<template>
	<div class="p-0 config-list">
		<DeviceCard
			:title="$t('config.batterysettings.entryLabel')"
			editable
			:error="chargePowerMissing"
			data-testid="batterysettings-entry"
			@edit="openModal('batterysettings')"
		>
			<template #icon
				><shopicon-regular-batterycharge></shopicon-regular-batterycharge
			></template>
			<template #tags>
				<div class="tags" data-testid="batterysettings-summary">
					<div class="d-flex gap-2 overflow-hidden">
						<div class="label flex-grow-1 text-truncate">
							{{ $t("config.batterysettings.gridChargeMode") }}
						</div>
						<div class="value text-truncate" data-testid="batterysettings-mode">
							{{ $t(`config.batterysettings.mode.${mode}`) }}
						</div>
					</div>
				</div>
			</template>
		</DeviceCard>

		<DeviceCard
			v-for="[name, icon] in tiles"
			:key="name"
			:title="$t(`config.${name}.entryLabel`)"
			editable
			:data-testid="`${name}-entry`"
			@edit="openModal(name)"
		>
			<template #icon><component :is="`shopicon-regular-${icon}`"></component></template>
		</DeviceCard>
	</div>
</template>

<script lang="ts">
import "@h2d2/shopicons/es/regular/checklist";
import "@h2d2/shopicons/es/regular/shield";
import "@h2d2/shopicons/es/regular/batterycharge";
import "@h2d2/shopicons/es/regular/lightning";
import "@h2d2/shopicons/es/regular/cloudsun";
import "@h2d2/shopicons/es/regular/settings";
import { defineComponent } from "vue";
import store from "@/store";
import { openModal } from "@/configModal";
import DeviceCard from "./DeviceCard.vue";
import { gridChargeMode } from "@/utils/gridChargeMode";

// Tiles of the load management details, laid out like the services. The settings
// themselves are in BatteryConfigModal (grid charging, identification),
// LmPrioritiesModal, LmShedGuardModal, PeakShavingModal, LmProfilesModal and
// LmAdvancedModal. The
// switches, the peak limit and the soc values live on the battery page.

// dialog and icon of the tiles after the battery's
const TILES = [
	["lmpriorities", "checklist"],
	["lmshedguard", "shield"],
	["peakshaving", "lightning"],
	["lmprofiles", "cloudsun"],
	["lmadvanced", "settings"],
];

export default defineComponent({
	name: "PeakShavingConfig",
	components: { DeviceCard },
	data() {
		return { tiles: TILES };
	},
	computed: {
		// the battery card shows what grid charging goes by
		mode() {
			return gridChargeMode(store.state.batteryGridChargeMode);
		},
		// an entity needs a known charge power, grid charging stays off without it
		chargePowerMissing(): boolean {
			return (
				!!store.state.peakShavingChargeEntity &&
				(store.state.peakShavingChargePowerEffective ?? 0) <= 0
			);
		},
	},
	methods: { openModal },
});
</script>
<style scoped>
.tags {
	display: grid;
	grid-template-columns: 1fr;
	grid-gap: 0.5rem;
}
.value {
	font-weight: bold;
	color: var(--bs-primary);
}
</style>
