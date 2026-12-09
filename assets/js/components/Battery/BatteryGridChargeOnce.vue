<template>
	<div class="once border-top pt-3 mt-3" data-testid="battery-grid-charge-once">
		<h6 class="mb-2">{{ $t("battery.gridChargeOnce.title") }}</h6>

		<!-- standard switch in front of the sentence: on starts, off stops -->
		<div class="form-check form-switch mb-0">
			<input
				id="batteryGridChargeOnceSwitch"
				:checked="running"
				class="form-check-input"
				type="checkbox"
				role="switch"
				data-testid="battery-grid-charge-once-switch"
				:aria-label="
					running
						? $t('battery.gridChargeOnce.cancel')
						: $t('battery.gridChargeOnce.start')
				"
				:disabled="busy"
				@change="toggle"
			/>
			<div v-if="running" class="form-check-label">
				<span data-testid="battery-grid-charge-once-status">
					{{ $t("battery.gridChargeOnce.running", { soc: fmtSoc(once.target) }) }} ·
					{{ whenText }} ·
					<span :class="once.active && !blockedText ? 'text-primary' : 'evcc-gray'">{{
						blockedText ||
						(once.active
							? $t("battery.gridChargeOnce.active")
							: $t("battery.gridChargeOnce.waiting"))
					}}</span>
				</span>
			</div>

			<form
				v-else
				id="batteryGridChargeOnceForm"
				class="form-check-label"
				@submit.prevent="start"
			>
				<i18n-t keypath="battery.gridChargeOnce.sentence" tag="span" scope="global">
					<template #soc>
						<InlineSocSelect
							id="batteryGridChargeOnceSoc"
							:options="socOptions"
							:selected="target"
							:label="fmtSoc(target)"
							nowrap
							@change="
								choice = parseInt(($event.target as HTMLInputElement).value, 10)
							"
						/>
					</template>
					<template #when>
						<CustomSelect
							id="batteryGridChargeOnceWhen"
							:options="whenOptions"
							:selected="when"
							:aria-label="$t('battery.gridChargeOnce.whenLabel')"
							data-testid="battery-grid-charge-once-when"
							inline
							@change="when = ($event.target as HTMLSelectElement).value"
						>
							<span
								v-if="when === 'now'"
								class="text-decoration-underline fw-bold text-nowrap"
							>
								{{ $t("battery.gridChargeOnce.now") }}
							</span>
							<!-- "bis" stays with the time when the sentence wraps -->
							<i18n-t
								v-else
								keypath="battery.gridChargeOnce.until"
								tag="span"
								class="text-nowrap"
								scope="global"
							>
								<template #time>
									<span class="text-decoration-underline fw-bold">{{
										when
									}}</span>
								</template>
							</i18n-t>
						</CustomSelect>
					</template>
				</i18n-t>
			</form>
		</div>

		<p
			v-if="optimizerNote && optimizerAutomatic"
			class="small text-muted mt-2 mb-0"
			data-testid="battery-grid-charge-once-optimizer"
		>
			{{ $t("battery.gridChargeOnce.optimizer") }}
		</p>

		<p v-if="error" class="text-danger small mt-2 mb-0">{{ error }}</p>
	</div>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import formatter from "@/mixins/formatter";
import api from "@/api";
import store from "@/store";
import { optimizerAutomaticOn } from "@/utils/optimizerAutomatic";
import { gridChargeBlockedKey } from "@/utils/gridChargeMode";
import CustomSelect from "../Helper/CustomSelect.vue";
import InlineSocSelect from "./InlineSocSelect.vue";

interface GridChargeOnce {
	target: number;
	until?: string | null;
	active?: boolean;
	last?: number;
}

// Custom extension: one-time grid charging up to a soc, right away or by a time
// of day at the cheapest slots, see core/site_lm_once.go
export default defineComponent({
	name: "BatteryGridChargeOnce",
	components: { CustomSelect, InlineSocSelect },
	mixins: [formatter],
	props: {
		// off inside the soc grid charging card, which has its own note
		optimizerNote: { type: Boolean, default: true },
	},
	data() {
		// when: "now" or a time of day HH:MM
		// choice: soc picked here, 0 = the last target from the server, else 80
		return { choice: 0, when: "now", busy: false, error: "" };
	},
	computed: {
		// the optimizer plans the charging in automatic mode, see core/site_optimizer_gate.go
		optimizerAutomatic(): boolean {
			return optimizerAutomaticOn(store.state?.optimizerAutomatic);
		},
		once(): GridChargeOnce {
			return store.state?.batteryGridChargeOnce || { target: 0 };
		},
		running(): boolean {
			return (this.once.target || 0) > 0;
		},
		// its slot is here, but charging is held back, see core/site_lm_grid_blocked.go
		blockedText(): string {
			const blocked = store.state?.batteryGridChargeBlocked;
			if (!this.once.active || !blocked?.reason) return "";
			return this.$t(gridChargeBlockedKey(blocked), {
				time: blocked.until ? this.fmtHourMinute(new Date(blocked.until)) : "",
			});
		},
		target(): number {
			return this.choice || this.once.last || 80;
		},
		soc(): number {
			return store.state?.battery?.soc || 0;
		},
		// only targets above the current soc make sense
		socOptions() {
			const options = [];
			for (let i = 100; i >= 10; i -= 5) {
				options.push({ value: i, name: this.fmtSoc(i), disabled: i <= this.soc });
			}
			return options;
		},
		// right away or by a time of day, every half hour
		whenOptions() {
			const options = [{ value: "now", name: this.$t("battery.gridChargeOnce.now") }];
			for (let m = 0; m < 24 * 60; m += 30) {
				const hh = String(Math.floor(m / 60)).padStart(2, "0");
				const time = `${hh}:${m % 60 ? "30" : "00"}`;
				options.push({
					value: time,
					name: this.$t("battery.gridChargeOnce.until", { time }),
				});
			}
			return options;
		},
		whenText(): string {
			if (!this.once.until) return this.$t("battery.gridChargeOnce.now");
			return this.$t("battery.gridChargeOnce.byTime", {
				time: this.fmtHourMinute(new Date(this.once.until)),
			});
		},
	},
	methods: {
		fmtSoc(soc: number) {
			return this.fmtPercentage(soc);
		},
		toggle(e: Event) {
			const on = (e.target as HTMLInputElement).checked;
			// the switch follows the state from the server, not the click
			(e.target as HTMLInputElement).checked = this.running;
			if (on) this.start();
			else this.cancel();
		},
		async start() {
			this.busy = true;
			this.error = "";
			try {
				const path =
					this.when !== "now"
						? `batterygridchargeonce/${this.target}/${encodeURIComponent(this.when)}`
						: `batterygridchargeonce/${this.target}`;
				await api.post(path);
			} catch (e: any) {
				this.error = e?.response?.data?.error || e?.message || String(e);
			}
			this.busy = false;
		},
		async cancel() {
			this.busy = true;
			this.error = "";
			try {
				await api.delete("batterygridchargeonce");
			} catch (e: any) {
				this.error = e?.response?.data?.error || e?.message || String(e);
			}
			this.busy = false;
		},
	},
});
</script>
