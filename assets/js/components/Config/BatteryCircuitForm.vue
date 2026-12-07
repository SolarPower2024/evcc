<template>
	<form class="container mx-0 px-0" data-testid="peakshaving-circuit-form" @submit.prevent="save">
		<p>{{ $t("config.peakshaving.circuitDescription") }}</p>
		<p v-if="error" class="text-danger">{{ error }}</p>
		<p v-else-if="!circuits.length" class="text-muted">
			{{ $t("config.peakshaving.circuitNoneConfigured") }}
		</p>

		<!-- the battery phases, moved here from the advanced settings, see core/site_lm_phases.go -->
		<FormRow
			v-if="circuits.length"
			id="lmAdvanced-phases"
			:label="$t('config.lmadvanced.phasesLabel')"
			:help="$t('config.lmadvanced.phasesHelp')"
		>
			<select
				id="lmAdvanced-phases"
				v-model.number="phases"
				class="form-select"
				data-testid="lmadvanced-phases"
			>
				<option v-if="phases === null" :value="null" disabled>–</option>
				<option :value="1">{{ $t("config.lmadvanced.phases1") }}</option>
				<option :value="3">{{ $t("config.lmadvanced.phases3") }}</option>
			</select>
			<div
				v-if="phases === null"
				class="text-danger small mt-1"
				data-testid="lmadvanced-phasesMissing"
			>
				{{ $t("config.lmadvanced.phasesMissing") }}
			</div>
		</FormRow>

		<div class="mt-4 d-flex justify-content-end">
			<button
				type="submit"
				class="btn btn-primary flex-grow-1 flex-sm-grow-0 px-4"
				data-testid="peakshaving-circuit-save"
				:disabled="saving || !changed"
			>
				<span
					v-if="saving"
					class="spinner-border spinner-border-sm"
					role="status"
					aria-hidden="true"
				></span>
				{{ $t("config.general.save") }}
			</button>
		</div>
	</form>
</template>

<script>
import FormRow from "./FormRow.vue";
import store from "@/store";
import api from "@/api";

// The home battery counts in the top circuit, like in evcc, and grid charging is
// checked against it - the peak limit is an economic target for discharging, not a
// constraint on charging. Its phases belong here: a circuit with a current limit
// needs them.
export default {
	name: "BatteryCircuitForm",
	components: { FormRow },
	emits: ["changed"],
	data() {
		return {
			saving: false,
			error: "",
			phases: 3,
			initialPhases: 3,
		};
	},
	computed: {
		changed() {
			return this.phases !== this.initialPhases;
		},
		circuits() {
			return Object.keys(store.state?.circuits || {});
		},
	},
	methods: {
		reset() {
			const adv = store?.state?.lmAdvanced || {};
			// not set but needed: empty until chosen
			const phases = adv.phasesMissing ? null : (adv.phases ?? 3);
			this.saving = false;
			this.error = "";
			this.phases = phases;
			this.initialPhases = phases;
		},
		async save() {
			this.saving = true;
			this.error = "";

			try {
				if (this.changed && this.phases !== null) {
					await api.post(`lmadvanced/phases/${this.phases}`);
					this.initialPhases = this.phases;
				}

				this.$emit("changed");
			} catch (e) {
				this.error = e?.response?.data?.error || e.message;
			}

			this.saving = false;
		},
	},
};
</script>
<style scoped>
.container {
	margin-left: calc(var(--bs-gutter-x) * -0.5);
	margin-right: calc(var(--bs-gutter-x) * -0.5);
	padding-right: 0;
}
</style>
