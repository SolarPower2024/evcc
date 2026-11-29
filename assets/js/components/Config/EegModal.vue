<template>
	<GenericModal
		id="eegModal"
		ref="modal"
		:title="$t('config.eeg.title')"
		data-testid="eeg-modal"
		config-modal-name="eeg"
		@open="open"
	>
		<p>{{ $t("config.eeg.description") }}</p>
		<p v-if="error" class="text-danger" data-testid="eeg-error">{{ error }}</p>

		<form class="container mx-0 px-0" @submit.prevent="save">
			<div
				v-for="side in sides"
				:key="side"
				class="mb-4"
				:data-testid="`eeg-section-${side}`"
			>
				<h6 class="mb-3">{{ $t(`config.eeg.${side}Title`) }}</h6>

				<FormRow
					:id="`eeg-${side}-entity`"
					:label="$t('config.eeg.entityLabel')"
					:help="
						side === 'import'
							? $t('config.eeg.importHelp')
							: $t('config.eeg.exportHelp')
					"
					optional
				>
					<input
						:id="`eeg-${side}-entity`"
						v-model="form[side].entity"
						type="text"
						class="form-control"
						:class="{ 'is-invalid': !pairOk(side) && !form[side].entity.trim() }"
						:placeholder="`sensor.eeg_${side}_energy`"
						:data-testid="`eeg-${side}-entity`"
					/>
				</FormRow>

				<FormRow :id="`eeg-${side}-price`" :label="$t('config.eeg.priceLabel')" optional>
					<div class="input-group">
						<input
							:id="`eeg-${side}-price`"
							v-model="form[side].price"
							type="text"
							inputmode="decimal"
							class="form-control text-end"
							:class="{
								'is-invalid':
									!priceOk(side) || (!pairOk(side) && !form[side].price),
							}"
							:data-testid="`eeg-${side}-price`"
						/>
						<span class="input-group-text">{{ unit }}</span>
					</div>
				</FormRow>

				<p
					v-if="!pairOk(side)"
					class="text-danger small mb-0"
					:data-testid="`eeg-${side}-hint`"
				>
					{{ $t("config.eeg.pairHint") }}
				</p>
			</div>

			<div class="mb-4" data-testid="eeg-section-battery">
				<h6 class="mb-3">{{ $t("config.eeg.batteryTitle") }}</h6>

				<FormRow
					id="eeg-battery-entity"
					:label="$t('config.eeg.batteryLabel')"
					:help="$t('config.eeg.batteryHelp')"
					optional
				>
					<input
						id="eeg-battery-entity"
						v-model="battery"
						type="text"
						class="form-control"
						placeholder="sensor.battery_price"
						data-testid="eeg-battery-entity"
					/>
				</FormRow>
			</div>

			<div class="mt-4 d-flex justify-content-between gap-2 flex-column flex-sm-row">
				<button
					type="button"
					class="btn btn-link text-muted btn-cancel"
					data-bs-dismiss="modal"
				>
					{{ $t("config.general.cancel") }}
				</button>

				<button
					type="submit"
					class="btn btn-primary order-1 order-sm-2 flex-grow-1 flex-sm-grow-0 px-4"
					:disabled="saving || !changed || !valid"
					data-testid="eeg-save"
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
	</GenericModal>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import GenericModal from "../Helper/GenericModal.vue";
import FormRow from "./FormRow.vue";
import formatter from "@/mixins/formatter";
import store from "@/store";
import api from "@/api";
import {
	eegBattery,
	eegPair,
	eegPairValid,
	eegPriceFromInput,
	eegPriceInputValid,
	eegPriceToInput,
	type EegSide,
} from "@/utils/eeg";

interface Pair {
	entity: string;
	price: string;
}

// Custom extension: the energy community (EEG), a Home Assistant counter and a
// price each for the import and the export. A pair counts with both, see
// core/site_eeg.go
export default defineComponent({
	name: "EegModal",
	components: { FormRow, GenericModal },
	mixins: [formatter],
	data() {
		return {
			sides: ["import", "export"] as EegSide[],
			saving: false,
			error: "",
			form: {
				import: { entity: "", price: "" },
				export: { entity: "", price: "" },
			} as Record<EegSide, Pair>,
			battery: "", // the mixed price of the home battery, an entity
			initial: "",
		};
	},
	computed: {
		currency() {
			return store.state?.currency;
		},
		factor(): number {
			return this.pricePerKWhDisplayFactor(this.currency);
		},
		unit(): string {
			return this.pricePerKWhUnit(this.currency);
		},
		changed(): boolean {
			return JSON.stringify([this.form, this.battery]) !== this.initial;
		},
		valid(): boolean {
			return this.sides.every((side) => this.pairOk(side) && this.priceOk(side));
		},
	},
	methods: {
		priceOf(side: EegSide): number | null {
			return eegPriceFromInput(this.form[side].price.trim(), this.factor);
		},
		priceOk(side: EegSide): boolean {
			return eegPriceInputValid(this.form[side].price.trim());
		},
		// counter and price both or none
		pairOk(side: EegSide): boolean {
			return eegPairValid(this.form[side].entity, this.priceOf(side));
		},
		open() {
			this.saving = false;
			this.error = "";
			for (const side of this.sides) {
				const { entity, price } = eegPair(store.state?.eeg, side);
				this.form[side] = { entity, price: eegPriceToInput(price, this.factor) };
			}
			this.battery = eegBattery(store.state?.eeg).entity;
			this.initial = JSON.stringify([this.form, this.battery]);
		},
		async save() {
			this.saving = true;
			this.error = "";

			try {
				await api.post("eeg", {
					importEntity: this.form.import.entity.trim(),
					importPrice: this.priceOf("import"),
					exportEntity: this.form.export.entity.trim(),
					exportPrice: this.priceOf("export"),
					batteryPriceEntity: this.battery.trim(),
				});
				(this.$refs["modal"] as unknown as { close(): void }).close();
			} catch (e: any) {
				// the backend rejects anything but an energy counter
				this.error = e?.response?.data?.error || e.message;
			}

			this.saving = false;
		},
	},
});
</script>
<style scoped>
.container {
	margin-left: calc(var(--bs-gutter-x) * -0.5);
	margin-right: calc(var(--bs-gutter-x) * -0.5);
	padding-right: 0;
}
</style>
