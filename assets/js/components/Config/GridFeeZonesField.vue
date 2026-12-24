<script lang="ts">
import PropertyZonesField from "./PropertyZonesField.vue";
import GridFeeZoneForm, { type GridFeeZone } from "./GridFeeZoneForm.vue";
import GridFeeZoneSummary from "./GridFeeZoneSummary.vue";

// Custom extension: evcc's zones field with the fork's zone form and summary, a
// zone holds mode and value instead of a price. Template and the other methods
// come from evcc.
export default {
	name: "GridFeeZonesField",
	extends: PropertyZonesField,
	components: { PropertyZoneForm: GridFeeZoneForm, PropertyZoneSummary: GridFeeZoneSummary },
	props: {
		// evcc requires it, the form names its value itself
		valueLabel: { type: String, default: "" },
	},
	methods: {
		addZone() {
			const zone: GridFeeZone = { mode: "abs", value: null, hours: "", days: "", months: "" };
			const newZones = [...(this.modelValue || []), zone];
			this.$emit("update:modelValue", newZones);
			this.$nextTick(() => this.startEdit(newZones.length - 1));
		},
		cancelEdit() {
			const index = this.editIndex;
			// a zone without value was just added
			if (
				index !== null &&
				(this.modelValue[index] as unknown as GridFeeZone)?.value === null
			) {
				this.removeZone(index);
			}
			this.editIndex = null;
		},
	},
};
</script>

<style scoped>
/* evcc's scoped style does not reach the inherited template */
.zones-field {
	width: 100%;
}
</style>
