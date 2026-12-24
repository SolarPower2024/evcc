<template>
	<div class="row mb-4" data-testid="loadpoint-currents-1p">
		<FormRow
			v-for="([key, id], i) in currents"
			:id="id"
			:key="key"
			:label="$t(`config.loadpoint.${key}Label`)"
			class="col-sm-6"
			:class="i ? 'mb-0' : 'mb-sm-0'"
			:warning="i ? maxCurrent1pWarning : undefined"
			optional
		>
			<div class="d-flex align-items-center gap-2">
				<PropertyField
					:id="id"
					v-model="values[key]"
					type="Float"
					unit="A"
					size="w-50 w-sm-100"
				/>
				<span v-if="values[key]" class="evcc-gray text-nowrap power-hint">
					≈ {{ fmtPhasePower(values[key], 1) }}
				</span>
			</div>
		</FormRow>
		<div class="col-12 form-text evcc-gray hyphenate">
			{{ $t("config.loadpoint.current1pHelp") }}
		</div>
	</div>

	<div class="row mb-4" data-testid="loadpoint-phase-delays">
		<FormRow
			v-for="([key, id], i) in delays"
			:id="id"
			:key="key"
			:label="$t(`config.loadpoint.${key}Label`)"
			class="col-sm-6"
			:class="i ? 'mb-0' : 'mb-sm-0'"
			optional
		>
			<PropertyField
				:id="id"
				v-model="values[key]"
				type="Duration"
				legacy-duration
				unit="minute"
				size="w-50 w-sm-100"
			/>
		</FormRow>
		<div class="col-12 form-text evcc-gray hyphenate">
			{{
				$t("config.loadpoint.phaseDelayHelp", {
					enableDelay: fmtDurationNs(values.thresholds.enable.delay, true, "m"),
					disableDelay: fmtDurationNs(values.thresholds.disable.delay, true, "m"),
				})
			}}
		</div>
	</div>
</template>

<script lang="ts">
import type { PropType } from "vue";
import FormRow from "./FormRow.vue";
import PropertyField from "./PropertyField.vue";
import formatter from "@/mixins/formatter";
import type { ConfigLoadpoint } from "@/types/evcc";

// value and input id of the fields, the second one of a row is the upper one
const CURRENTS = [
	["minCurrent1p", "loadpointMinCurrent1p"],
	["maxCurrent1p", "loadpointMaxCurrent1p"],
] as const;
const DELAYS = [
	["phaseScale3pDelay", "loadpointPhaseScale3pDelay"],
	["phaseScale1pDelay", "loadpointPhaseScale1pDelay"],
] as const;

// Custom extension: 1p current limits and phase switching delays in the
// loadpoint settings, see core/loadpoint_phasecurrents.go. Edits the fields of
// the loadpoint modal's values in place, like its own fields do.
export default {
	name: "PhaseSwitchFields",
	components: { FormRow, PropertyField },
	mixins: [formatter],
	props: {
		values: { type: Object as PropType<ConfigLoadpoint>, required: true },
	},
	data() {
		return { currents: CURRENTS, delays: DELAYS };
	},
	computed: {
		maxCurrent1pWarning() {
			// the 1p range as it applies: empty fields fall back to the regular ones
			const { minCurrent, maxCurrent, minCurrent1p, maxCurrent1p } = this.values;
			return (minCurrent1p || maxCurrent1p) &&
				(maxCurrent1p || maxCurrent) < (minCurrent1p || minCurrent)
				? this.$t("config.loadpoint.maxCurrent1pHelp")
				: undefined;
		},
	},
};

// emptyUnsetPhaseSwitch shows unset values (0) as empty fields
export function emptyUnsetPhaseSwitch(values: ConfigLoadpoint) {
	for (const [key] of [...CURRENTS, ...DELAYS]) {
		if (!values[key]) {
			values[key] = undefined;
		}
	}
}
</script>

<style scoped>
.power-hint {
	/* fits "≈ 11.1 kW", keeps input width stable */
	min-width: 9ch;
}
</style>
