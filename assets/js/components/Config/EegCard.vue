<template>
	<DeviceCard
		v-if="configured"
		id="eeg"
		:title="$t('config.eeg.title')"
		editable
		data-testid="eeg-card"
		@edit="openModal('eeg')"
	>
		<template #icon>
			<shopicon-regular-receivepayment></shopicon-regular-receivepayment>
		</template>
		<template #tags>
			<div
				v-for="side in sides"
				:key="side"
				class="eeg-row mt-2 d-flex gap-2 align-items-baseline"
				:data-testid="`eeg-${side}`"
			>
				<div class="label flex-grow-1 text-truncate">
					{{ $t(`config.eeg.${side}Title`) }}
				</div>
				<button
					type="button"
					class="btn btn-link p-0 value text-nowrap"
					:class="{ missing: status(side) === 'incomplete' }"
					:title="pair(side).entity || undefined"
					:data-testid="`eeg-${side}-open`"
					@click.stop="openModal('eeg')"
				>
					{{ statusText(side) }}
				</button>
			</div>
			<div
				v-if="showBattery"
				class="eeg-row mt-2 d-flex gap-2 align-items-baseline"
				data-testid="eeg-battery"
			>
				<div class="label flex-grow-1 text-truncate">
					{{ $t("config.eeg.batteryTitle") }}
				</div>
				<button
					type="button"
					class="btn btn-link p-0 value text-nowrap"
					:title="battery.entity || undefined"
					data-testid="eeg-battery-open"
					@click.stop="openModal('eeg')"
				>
					{{ batteryText }}
				</button>
			</div>
		</template>
	</DeviceCard>
	<NewDeviceButton
		v-else-if="canAdd"
		:title="$t('config.eeg.add')"
		data-testid="add-eeg"
		@click="openModal('eeg')"
	/>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import "@h2d2/shopicons/es/regular/receivepayment";
import DeviceCard from "./DeviceCard.vue";
import NewDeviceButton from "./NewDeviceButton.vue";
import formatter from "@/mixins/formatter";
import store from "@/store";
import { openModal } from "@/configModal";
import {
	eegBattery,
	eegBatteryStatus,
	eegConfigured,
	eegPair,
	eegPairStatus,
	type EegSide,
} from "@/utils/eeg";

// Custom extension: the card of the energy community (EEG) in the tariffs, a
// pair each for import and export, see core/site_eeg.go. Without an entry it is
// the button to add it.
export default defineComponent({
	name: "EegCard",
	components: { DeviceCard, NewDeviceButton },
	mixins: [formatter],
	props: {
		// the card is added below the feed-in tariff
		canAdd: Boolean,
	},
	data() {
		return { sides: ["import", "export"] as EegSide[] };
	},
	computed: {
		configured(): boolean {
			return eegConfigured(store.state?.eeg);
		},
		currency() {
			return store.state?.currency;
		},
		battery() {
			return eegBattery(store.state?.eeg);
		},
		showBattery(): boolean {
			return !!this.battery.entity || !!store.state?.battery?.devices?.length;
		},
		// the mixed price of the home battery, no pair needed
		batteryText(): string {
			switch (eegBatteryStatus(store.state?.eeg)) {
				case "set":
					return this.fmtPricePerKWh(this.battery.price ?? 0, this.currency, true);
				case "noValue":
					return this.$t("config.eeg.batteryNoValue");
				default:
					return this.$t("config.eeg.batteryAuto");
			}
		},
	},
	methods: {
		openModal,
		pair(side: EegSide) {
			return eegPair(store.state?.eeg, side);
		},
		status(side: EegSide) {
			return eegPairStatus(store.state?.eeg, side);
		},
		statusText(side: EegSide): string {
			const { price } = this.pair(side);
			switch (this.status(side)) {
				case "set":
					return this.fmtPricePerKWh(price ?? 0, this.currency, true);
				case "incomplete":
					return this.$t("config.eeg.incomplete");
				default:
					return this.$t("config.eeg.none");
			}
		},
	},
});
</script>

<style scoped>
.value {
	font-weight: bold;
	color: var(--bs-primary);
}
.value.missing {
	color: var(--bs-danger);
}
.label {
	min-width: 0;
}
</style>
