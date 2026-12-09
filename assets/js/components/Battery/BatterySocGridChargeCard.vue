<template>
	<Card :title="$t('batterySettings.socGridChargeTab')" :subtitle="subtitle">
		<div class="form-check form-switch mb-3">
			<input
				id="batterySocGridCharge"
				:checked="enabled"
				class="form-check-input"
				type="checkbox"
				role="switch"
				data-testid="battery-soc-grid-charge-switch"
				@change="changeEnabled"
			/>
			<label class="form-check-label" for="batterySocGridCharge">
				{{ $t("battery.socGridCharge.enable") }}
			</label>
		</div>

		<div class="d-flex gap-3">
			<shopicon-regular-batterythreequarters
				size="s"
				class="text-primary flex-shrink-0 mt-1"
			></shopicon-regular-batterythreequarters>
			<i18n-t keypath="battery.socGridCharge.range" tag="p" class="mb-0" scope="global">
				<template #start>
					<InlineSocSelect
						id="batterySocGridChargeStart"
						:options="startOptions"
						:selected="selectedStart"
						:label="fmtSoc(selectedStart)"
						nowrap
						@change="changeStart"
					/>
				</template>
				<template #stop>
					<InlineSocSelect
						id="batterySocGridChargeStop"
						:options="stopOptions"
						:selected="selectedStop"
						:label="fmtSoc(selectedStop)"
						nowrap
						@change="changeStop"
					/>
				</template>
			</i18n-t>
		</div>
		<p
			v-if="blockedText"
			class="fw-bold mt-3 mb-0"
			data-testid="battery-soc-grid-charge-blocked"
		>
			{{ blockedText }}
		</p>
		<p
			v-if="stopAboveReserve"
			class="alert alert-warning mt-3 mb-0 py-2 small"
			data-testid="battery-soc-grid-charge-reserve"
		>
			{{ $t("battery.socGridCharge.reserve", { reserve: fmtSoc(peakReserve) }) }}
		</p>
		<!-- custom: one-time grid charging, see core/site_lm_once.go -->
		<!-- one note for the card: the soc note below covers the one-time charging -->
		<BatteryGridChargeOnce :optimizer-note="false" />
		<p
			v-if="optimizerAutomatic"
			class="small text-muted mt-3 mb-0"
			data-testid="battery-soc-grid-charge-optimizer"
		>
			{{ $t("battery.socGridCharge.optimizer") }}
		</p>
		<div
			v-if="error"
			class="alert alert-danger mt-3 mb-0 py-2 small"
			data-testid="battery-soc-grid-charge-error"
		>
			{{ error }}
		</div>
	</Card>
</template>

<script lang="ts">
import "@h2d2/shopicons/es/regular/batterythreequarters";
import { defineComponent } from "vue";
import formatter from "@/mixins/formatter";
import api from "@/api";
import store from "@/store";
import { socSteps } from "@/utils/socSteps";
import { optimizerAutomaticOn } from "@/utils/optimizerAutomatic";
import {
	gridChargeBlockedKey,
	socStopAboveReserve,
	type GridChargeBlocked,
} from "@/utils/gridChargeMode";
import Card from "../Helper/Card.vue";
import InlineSocSelect from "./InlineSocSelect.vue";
import BatteryGridChargeOnce from "./BatteryGridChargeOnce.vue";

// Soc-based grid charging: charge the home battery from the grid between a start
// and a stop soc, independent of the price-based grid charge limit.
export default defineComponent({
	name: "BatterySocGridChargeCard",
	components: { Card, InlineSocSelect, BatteryGridChargeOnce },
	mixins: [formatter],
	props: {
		enabled: Boolean,
		active: Boolean,
		startSoc: { type: Number, default: 20 },
		stopSoc: { type: Number, default: 80 },
	},
	data() {
		return {
			selectedStart: 20,
			selectedStop: 80,
			error: "",
		};
	},
	computed: {
		// the optimizer plans the charging in automatic mode, see core/site_optimizer_gate.go
		optimizerAutomatic(): boolean {
			return optimizerAutomaticOn(store.state?.optimizerAutomatic);
		},
		peakReserve(): number {
			return store.state?.peakShavingReserve ?? 0;
		},
		// a stop above the peak shaving reserve charges for the house, see utils/gridChargeMode.ts
		stopAboveReserve(): boolean {
			return socStopAboveReserve(
				this.enabled,
				!!store.state?.peakShaving,
				this.peakReserve,
				this.selectedStop
			);
		},
		// asks for charging and is held back, see core/site_lm_grid_blocked.go
		blocked(): GridChargeBlocked | null {
			const blocked = store.state?.batteryGridChargeBlocked;
			return this.enabled && !this.active && blocked?.soc && blocked.reason ? blocked : null;
		},
		// in the card, the subtitle is cut off on a phone; the optimizer has its own note
		blockedText(): string {
			if (!this.blocked || this.blocked.reason === "optimizer") return "";
			const until = this.blocked.until;
			return this.$t(gridChargeBlockedKey(this.blocked), {
				time: until ? this.fmtHourMinute(new Date(until)) : "",
			});
		},
		subtitle(): string {
			let key = this.active ? "active" : this.enabled ? "waiting" : "off";
			if (this.blocked) key = this.blockedText ? "paused" : "automatic";
			return this.$t(`battery.socGridCharge.${key}`);
		},
		// a Marstek gets 1 % steps from 15 % down to its minimum, see utils/socSteps.ts
		marstek(): boolean {
			return store.state?.peakShavingBatteryType === "marstek";
		},
		// the backend rejects a start at or above the stop, so those values are not offered
		startOptions() {
			return socSteps(95, 0, this.marstek, this.selectedStart).map((i) => ({
				value: i,
				name: this.fmtSoc(i),
				disabled: i >= this.selectedStop,
			}));
		},
		stopOptions() {
			return socSteps(100, 5, this.marstek, this.selectedStop).map((i) => ({
				value: i,
				name: this.fmtSoc(i),
				disabled: i <= this.selectedStart,
			}));
		},
	},
	watch: {
		startSoc: {
			handler(soc) {
				this.selectedStart = soc;
			},
			immediate: true,
		},
		stopSoc: {
			handler(soc) {
				this.selectedStop = soc;
			},
			immediate: true,
		},
	},
	methods: {
		async changeEnabled(e: Event) {
			const target = e.target as HTMLInputElement;
			this.error = "";
			try {
				await api.post(`batterysocgridcharge/${target.checked}`);
			} catch (err: any) {
				target.checked = this.enabled; // revert to stay in sync with state
				this.error = this.apiError(err);
				console.error(err);
			}
		},
		async changeStart($event: Event) {
			const soc = parseInt(($event.target as HTMLInputElement).value, 10);
			const previous = this.selectedStart;
			this.selectedStart = soc;
			this.error = "";
			try {
				await api.post(`batterysocgridchargestart/${encodeURIComponent(soc)}`);
			} catch (err: any) {
				this.selectedStart = previous;
				this.error = this.apiError(err);
				console.error(err);
			}
		},
		async changeStop($event: Event) {
			const soc = parseInt(($event.target as HTMLInputElement).value, 10);
			const previous = this.selectedStop;
			this.selectedStop = soc;
			this.error = "";
			try {
				await api.post(`batterysocgridchargestop/${encodeURIComponent(soc)}`);
			} catch (err: any) {
				this.selectedStop = previous;
				this.error = this.apiError(err);
				console.error(err);
			}
		},
		apiError(err: any): string {
			return err?.response?.data?.error || err?.message || "error";
		},
		fmtSoc(soc: number) {
			return this.fmtPercentage(soc);
		},
	},
});
</script>
