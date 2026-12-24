<template>
	<GenericModal
		id="lmAdvancedModal"
		ref="modal"
		:title="$t('config.lmadvanced.title')"
		data-testid="lmadvanced-modal"
		config-modal-name="lmadvanced"
		@open="open"
	>
		<p>{{ $t("config.lmadvanced.description") }}</p>
		<p v-if="error" class="text-danger">{{ error }}</p>

		<form ref="form" class="container mx-0 px-0" @submit.prevent="save">
			<!-- the settings in closed groups, so the dialog stays short on a phone -->
			<section v-for="(g, i) in groups" :key="g" :class="{ 'border-top': i > 0 }">
				<button
					type="button"
					class="btn btn-link group-toggle w-100 px-0 d-flex justify-content-between align-items-center text-reset text-decoration-none fw-bold"
					:aria-expanded="!!openGroups[g]"
					:data-testid="`lmadvanced-group-${g}`"
					@click="openGroups[g] = !openGroups[g]"
				>
					{{ $t(`config.lmadvanced.group.${g}`) }}
					<DropdownIcon class="icon" :class="{ iconUp: openGroups[g] }" />
				</button>
				<div v-show="openGroups[g]" class="pt-2">
					<FormRow
						v-for="field in fieldsOf(g)"
						:id="`lmAdvanced-${field.name}`"
						:key="field.name"
						:label="$t(`config.lmadvanced.${field.name}Label`)"
						:help="$t(`config.lmadvanced.${field.name}Help`)"
					>
						<div class="input-group">
							<input
								:id="`lmAdvanced-${field.name}`"
								v-model.number="values[field.name]"
								type="number"
								step="any"
								class="form-control"
								:data-testid="`lmadvanced-${field.name}`"
							/>
							<span class="input-group-text">{{ field.unit }}</span>
						</div>
					</FormRow>

					<template v-if="g === 'optimizer'">
						<FormRow
							id="lmAdvanced-percentile"
							:label="$t('config.lmadvanced.percentileLabel')"
							:help="$t('config.lmadvanced.percentileHelp')"
						>
							<select
								id="lmAdvanced-percentile"
								v-model.number="percentile"
								class="form-select"
								data-testid="lmadvanced-percentile"
							>
								<option v-for="p in percentiles" :key="p" :value="p">
									{{
										p
											? $t("config.lmadvanced.percentileValue", {
													percentile: p,
												})
											: $t("config.lmadvanced.percentileAverage")
									}}
								</option>
							</select>
						</FormRow>

						<!-- custom: export forecast of the optimizer to Home Assistant, see core/site_lm_export_forecast.go -->
						<FormRow
							id="lmAdvanced-exportForecast"
							:label="$t('config.lmadvanced.exportForecastLabel')"
							:help="$t('config.lmadvanced.exportForecastHelp')"
						>
							<input
								id="lmAdvanced-exportForecast"
								v-model.trim="exportForecast"
								type="text"
								class="form-control"
								placeholder="sensor.evcc_einspeiseprognose"
								autocomplete="off"
								data-testid="lmadvanced-exportForecast"
								@input="exportForecastError = ''"
							/>
							<p
								v-if="exportForecastError"
								class="text-danger small mt-1 mb-0"
								data-testid="lmadvanced-exportForecast-error"
							>
								{{ exportForecastError }}
							</p>
						</FormRow>
					</template>
				</div>
			</section>

			<SaveFooter
				cancel
				:saving="saving"
				:disabled="!changed.length && !percentileChanged && !exportForecastChanged"
			/>
		</form>
	</GenericModal>
</template>

<script>
import GenericModal from "../Helper/GenericModal.vue";
import FormRow from "./FormRow.vue";
import SaveFooter from "./SaveFooter.vue";
import DropdownIcon from "../MaterialIcon/Dropdown.vue";
import store from "@/store";
import api from "@/api";

// Ranges as checked by the server, see core/site_lm_advanced.go. The inputs have
// no min, max or step: the browser would block the submit without a message.
// group: the section of the dialog, see GROUPS.
// all of them whole numbers
const FIELDS = [
	{ name: "timeout", group: "lm", unit: "min", min: 1, max: 60, default: 10 },
	{ name: "peakFreeze", group: "peak", unit: "min", min: 1, max: 14, default: 12 },
	{ name: "holdOff", group: "gridCharge", unit: "min", min: 1, max: 60, default: 5 },
	{ name: "gridChargeWindow", group: "gridCharge", unit: "h", min: 1, max: 24, default: 3 },
];

const GROUPS = ["lm", "peak", "gridCharge", "optimizer"];

// Advanced load management settings. Each value overrides the default; the
// dialog shows the values in effect.
export default {
	name: "LmAdvancedModal",
	components: { DropdownIcon, FormRow, GenericModal, SaveFooter },
	emits: ["changed"],
	data() {
		return {
			saving: false,
			error: "",
			values: {},
			initial: {},
			percentile: 0,
			initialPercentile: 0,
			exportForecast: "",
			initialExportForecast: "",
			exportForecastError: "",
			groups: GROUPS,
			openGroups: {},
		};
	},
	computed: {
		percentiles() {
			// upstream profilePercentile in %, 0 = average
			const res = [0, 60, 70, 80, 90];
			return res.includes(this.initialPercentile)
				? res
				: [...res, this.initialPercentile].sort((a, b) => a - b);
		},
		percentileChanged() {
			return this.percentile !== this.initialPercentile;
		},
		exportForecastChanged() {
			return this.exportForecast !== this.initialExportForecast;
		},
		changed() {
			return Object.keys(this.values).filter(
				(name) => this.values[name] !== this.initial[name]
			);
		},
	},
	methods: {
		fieldsOf(group) {
			return FIELDS.filter((f) => f.group === group);
		},
		open() {
			const state = store.state?.lmAdvanced || {};
			const values = {};
			FIELDS.forEach((f) => (values[f.name] = state[f.name] ?? f.default));

			this.saving = false;
			this.error = "";
			this.values = { ...values };
			this.initial = { ...values };
			this.percentile = store.state?.profilePercentile ?? 0;
			this.initialPercentile = this.percentile;
			this.exportForecast = state.exportForecastEntity || "";
			this.initialExportForecast = this.exportForecast;
			this.exportForecastError = "";
			this.openGroups = {};
		},
		invalidField() {
			return FIELDS.find((f) => {
				const v = this.values[f.name];
				return !Number.isInteger(v) || v < f.min || v > f.max;
			});
		},
		async save() {
			const invalid = this.invalidField();
			if (invalid) {
				this.openGroups[invalid.group] = true;
				this.error = this.$t("config.lmadvanced.invalid", {
					label: this.$t(`config.lmadvanced.${invalid.name}Label`),
					min: invalid.min,
					max: invalid.max,
				});
				return;
			}

			this.exportForecastError = "";
			if (this.exportForecast && !/^sensor\.[a-z0-9_]+$/.test(this.exportForecast)) {
				this.exportForecastError = this.$t("config.lmadvanced.exportForecastInvalid");
				this.openGroups.optimizer = true;
				return;
			}

			this.saving = true;
			this.error = "";

			try {
				if (this.percentileChanged) {
					if (this.percentile) {
						await api.post(`profilepercentile/${this.percentile}`);
					} else {
						await api.delete("profilepercentile");
					}
				}
				for (const name of this.changed) {
					await api.post(`lmadvanced/${name}/${this.values[name]}`);
				}
			} catch (e) {
				this.error = e?.response?.data?.error || e.message;
				this.saving = false;
				return;
			}

			// the others are saved: only the export field is left to save
			this.initial = { ...this.values };
			this.initialPercentile = this.percentile;
			this.$emit("changed");

			// last, as only this one can fail on the connection to Home Assistant
			try {
				if (this.exportForecastChanged) {
					if (this.exportForecast) {
						await api.post(
							`lmexportforecast/${encodeURIComponent(this.exportForecast)}`
						);
					} else {
						await api.delete("lmexportforecast");
					}
					this.initialExportForecast = this.exportForecast;
				}
				this.$refs.modal.close();
			} catch (e) {
				this.exportForecastError = e?.response?.data?.error || e.message;
				this.openGroups.optimizer = true;
			}

			this.saving = false;
		},
	},
};
</script>
<style scoped>
.group-toggle {
	min-height: 3rem;
}
.icon {
	transition: transform var(--evcc-transition-medium) ease;
}
.iconUp {
	transform: rotate(-180deg);
}
</style>
