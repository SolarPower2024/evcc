<template>
	<GenericModal
		id="peakShavingModal"
		ref="modal"
		:title="$t('config.peakshaving.title')"
		data-testid="peakshaving-modal"
		config-modal-name="peakshaving"
		@open="open"
	>
		<p>{{ $t("config.peakshaving.description") }}</p>
		<p v-if="error" class="text-danger">{{ error }}</p>

		<form ref="form" class="container mx-0 px-0" @submit.prevent="save">
			<!-- custom: battery types Marstek (Omnibattery) and BYD (evcc Peak Fronius), see core/site_peak_ext.go -->
			<h6 class="mb-3" data-testid="peakshaving-control-title">
				{{ $t("config.peakshaving.controlTitle") }}
			</h6>
			<FormRow
				id="peakShavingBatteryType"
				:label="$t('config.peakshaving.batteryTypeLabel')"
				:help="$t('config.peakshaving.batteryTypeHelp')"
			>
				<select
					id="peakShavingBatteryType"
					v-model="batteryType"
					class="form-select"
					data-testid="peakshaving-battery-type"
				>
					<option value="marstek">Marstek (Omnibattery)</option>
					<option value="byd">BYD (evcc Peak Fronius)</option>
				</select>
			</FormRow>

			<FormRow
				id="peakShavingProtSwitch"
				:label="$t('config.peakshaving.protSwitchLabel')"
				:help="$t('config.peakshaving.protSwitchHelp')"
			>
				<input
					id="peakShavingProtSwitch"
					v-model="protSwitch"
					type="text"
					class="form-control"
					:placeholder="placeholder.protSwitch"
					data-testid="peakshaving-prot-switch"
				/>
			</FormRow>

			<FormRow
				id="peakShavingProtLimit"
				:label="$t('config.peakshaving.protLimitLabel')"
				:help="$t('config.peakshaving.protLimitHelp')"
			>
				<input
					id="peakShavingProtLimit"
					v-model="protLimit"
					type="text"
					class="form-control"
					:placeholder="placeholder.protLimit"
					data-testid="peakshaving-prot-limit"
				/>
			</FormRow>

			<FormRow
				id="peakShavingProtSoc"
				:label="$t('config.peakshaving.protSocLabel')"
				:help="$t('config.peakshaving.protSocHelp')"
			>
				<input
					id="peakShavingProtSoc"
					v-model="protSoc"
					type="text"
					class="form-control"
					:placeholder="placeholder.protSoc"
					data-testid="peakshaving-prot-soc"
				/>
			</FormRow>

			<!-- grid charging of a Marstek: the manual control and the mode (site_peak_omni.go) or
			the request (site_peak_request.go) -->
			<template v-if="batteryType === 'marstek'">
				<h6 class="mt-4 mb-3" data-testid="peakshaving-gridcharge-title">
					{{ $t("config.peakshaving.gridChargeTitle") }}
				</h6>
				<FormRow
					id="peakShavingMarstekControl"
					:label="$t('config.peakshaving.marstekControlLabel')"
					:help="$t('config.peakshaving.marstekControlHelp')"
				>
					<select
						id="peakShavingMarstekControl"
						v-model="marstekControl"
						class="form-select"
						data-testid="peakshaving-marstek-control"
					>
						<option value="manual">
							{{ $t("config.peakshaving.marstekControlManual") }}
						</option>
						<option value="request">
							{{ $t("config.peakshaving.marstekControlRequest") }}
						</option>
					</select>
				</FormRow>

				<template v-if="marstekControl === 'request'">
					<FormRow
						id="peakShavingRequestEntity"
						:label="$t('config.peakshaving.requestEntityLabel')"
						:help="$t('config.peakshaving.requestEntityHelp')"
					>
						<input
							id="peakShavingRequestEntity"
							v-model="requestEntity"
							type="text"
							class="form-control"
							placeholder="select.omnibattery_evcc_request"
							data-testid="peakshaving-request-entity"
						/>
					</FormRow>

					<FormRow
						id="peakShavingRequestPowerEntity"
						:label="$t('config.peakshaving.requestPowerEntityLabel')"
						:help="$t('config.peakshaving.requestPowerEntityHelp')"
					>
						<input
							id="peakShavingRequestPowerEntity"
							v-model="requestPowerEntity"
							type="text"
							class="form-control"
							placeholder="number.omnibattery_evcc_grid_charge_power"
							data-testid="peakshaving-request-power-entity"
						/>
					</FormRow>
				</template>
				<template v-else>
					<FormRow
						id="peakShavingManualEntity"
						:label="$t('config.peakshaving.manualEntityLabel')"
						:help="$t('config.peakshaving.manualEntityHelp')"
					>
						<input
							id="peakShavingManualEntity"
							v-model="manualEntity"
							type="text"
							class="form-control"
							placeholder="switch.marstek_venus_battery_manual_mode"
							data-testid="peakshaving-manual-entity"
						/>
					</FormRow>

					<FormRow
						id="peakShavingModeEntity"
						:label="$t('config.peakshaving.modeEntityLabel')"
						:help="$t('config.peakshaving.modeEntityHelp')"
					>
						<input
							id="peakShavingModeEntity"
							v-model="modeEntity"
							type="text"
							class="form-control"
							placeholder="select.marstek_venus_1_betriebsmodus_erzwingen"
							data-testid="peakshaving-mode-entity"
						/>
					</FormRow>
				</template>
			</template>

			<p class="small" data-testid="peakshaving-source">
				{{ $t("config.peakshaving.sourceLabel") }}:
				<strong>{{ sourceText }}</strong>
			</p>

			<!-- who measures the 15 minute window, see core/site_peak_window.go -->
			<FormRow
				id="peakShavingWindowSource"
				:label="$t('config.peakshaving.windowLabel')"
				:help="$t('config.peakshaving.windowHelp')"
			>
				<select
					id="peakShavingWindowSource"
					v-model="windowSource"
					class="form-select"
					data-testid="peakshaving-window-source"
				>
					<option value="evcc">evcc</option>
					<option value="ha">Home Assistant</option>
				</select>
			</FormRow>

			<FormRow
				id="peakShavingWindowSwitch"
				:label="$t('config.peakshaving.windowSwitchLabel')"
				:help="$t('config.peakshaving.windowSwitchHelp')"
				optional
			>
				<input
					id="peakShavingWindowSwitch"
					v-model="windowSwitch"
					type="text"
					class="form-control"
					:placeholder="placeholder.windowSwitch"
					data-testid="peakshaving-window-switch"
				/>
			</FormRow>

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
	</GenericModal>
</template>

<script>
import GenericModal from "../Helper/GenericModal.vue";
import FormRow from "./FormRow.vue";
import store from "@/store";
import api from "@/api";

// Switch, limit and soc threshold of the peak shaving controller in Home Assistant
// (Omnibattery for a Marstek, evcc Peak Fronius for a BYD) and the energy sensor
// metering the 15 minute window, who measures the window (evcc or the controller in
// Home Assistant) with its optional switch; for the battery type Marstek also the switch of
// the manual control and the select of the forced mode (grid charging), or the request and
// its grid charge power, chosen with Ansteuerung. The switch, the peak limit and the reserve soc are
// operating controls and live on the battery page.
export default {
	name: "PeakShavingModal",
	components: { FormRow, GenericModal },
	emits: ["changed"],
	data() {
		return {
			saving: false,
			error: "",
			batteryType: "byd",
			initialBatteryType: "byd",
			manualEntity: "",
			initialManualEntity: "",
			modeEntity: "",
			initialModeEntity: "",
			marstekControl: "manual",
			initialMarstekControl: "manual",
			requestEntity: "",
			initialRequestEntity: "",
			requestPowerEntity: "",
			initialRequestPowerEntity: "",
			protSwitch: "",
			initialProtSwitch: "",
			protLimit: "",
			initialProtLimit: "",
			protSoc: "",
			initialProtSoc: "",
			windowSource: "evcc",
			initialWindowSource: "evcc",
			windowSwitch: "",
			initialWindowSwitch: "",
		};
	},
	computed: {
		batteryTypeChanged() {
			return this.batteryType !== this.initialBatteryType;
		},
		// the manual control and the mode are for a Marstek only, so not saved otherwise
		marstekChanged() {
			return (
				this.batteryType === "marstek" &&
				(this.manualEntity.trim() !== this.initialManualEntity ||
					this.modeEntity.trim() !== this.initialModeEntity ||
					this.marstekControl !== this.initialMarstekControl ||
					this.requestEntity.trim() !== this.initialRequestEntity ||
					this.requestPowerEntity.trim() !== this.initialRequestPowerEntity)
			);
		},
		protChanged() {
			return (
				this.protSwitch.trim() !== this.initialProtSwitch ||
				this.protLimit.trim() !== this.initialProtLimit ||
				this.protSoc.trim() !== this.initialProtSoc
			);
		},
		windowChanged() {
			return (
				this.windowSource !== this.initialWindowSource ||
				this.windowSwitch.trim() !== this.initialWindowSwitch
			);
		},
		placeholder() {
			if (this.batteryType === "marstek") {
				return {
					protSwitch: "switch.marstek_venus_system_spitzenlastkappung",
					protLimit: "number.marstek_venus_system_spitzenlastkappung_limit",
					protSoc: "number.marstek_venus_system_spitzenlastkappung_soc_schwelle",
					windowSwitch: "switch.omnibattery_peak_window_15min_enabled",
				};
			}
			return {
				protSwitch: "switch.evcc_peak_fronius_peak_shaving",
				protLimit: "number.evcc_peak_fronius_limit",
				protSoc: "number.evcc_peak_fronius_soc_threshold",
				windowSwitch: "switch.evcc_peak_fronius_window",
			};
		},
		changed() {
			return (
				this.batteryTypeChanged ||
				this.marstekChanged ||
				this.protChanged ||
				this.windowChanged
			);
		},
		sourceText() {
			const source = store?.state?.peakShavingSource || "power";
			return this.$t(`config.peakshaving.source.${source}`);
		},
	},
	methods: {
		reset() {
			const manualEntity = store?.state?.peakShavingManualEntity || "";
			const modeEntity = store?.state?.peakShavingModeEntity || "";
			const marstekControl = store?.state?.peakShavingMarstekControl || "manual";
			const requestEntity = store?.state?.peakShavingRequestEntity || "";
			const requestPowerEntity = store?.state?.peakShavingRequestPowerEntity || "";
			const protSwitch = store?.state?.peakShavingProtSwitch || "";
			const protLimit = store?.state?.peakShavingProtLimit || "";
			const protSoc = store?.state?.peakShavingProtSoc || "";
			const batteryType = store?.state?.peakShavingBatteryType || "byd";
			const windowSource = store?.state?.peakShavingWindowSource || "evcc";
			const windowSwitch = store?.state?.peakShavingWindowSwitch || "";
			this.saving = false;
			this.error = "";
			this.batteryType = batteryType;
			this.initialBatteryType = batteryType;
			this.manualEntity = manualEntity;
			this.initialManualEntity = manualEntity;
			this.modeEntity = modeEntity;
			this.initialModeEntity = modeEntity;
			this.marstekControl = marstekControl;
			this.initialMarstekControl = marstekControl;
			this.requestEntity = requestEntity;
			this.initialRequestEntity = requestEntity;
			this.requestPowerEntity = requestPowerEntity;
			this.initialRequestPowerEntity = requestPowerEntity;
			this.protSwitch = protSwitch;
			this.initialProtSwitch = protSwitch;
			this.protLimit = protLimit;
			this.initialProtLimit = protLimit;
			this.protSoc = protSoc;
			this.initialProtSoc = protSoc;
			this.windowSource = windowSource;
			this.initialWindowSource = windowSource;
			this.windowSwitch = windowSwitch;
			this.initialWindowSwitch = windowSwitch;
		},
		open() {
			this.reset();
		},
		// an empty entity removes the setting
		async postEntity(route, entity) {
			if (entity) {
				await api.post(`${route}/${encodeURIComponent(entity)}`);
			} else {
				await api.delete(route);
			}
		},
		async save() {
			// peak shaving cannot run without the three entities of the controller; the
			// manual switch and mode (Marstek) are for grid charging
			if (
				store?.state?.peakShaving &&
				(!this.protSwitch.trim() || !this.protLimit.trim() || !this.protSoc.trim())
			) {
				this.error = this.$t("config.peakshaving.protRequired");
				return;
			}

			this.saving = true;
			this.error = "";

			try {
				// the entities first, the backend checks them; the type only changes
				// once they are accepted
				const protSwitch = this.protSwitch.trim();
				if (protSwitch !== this.initialProtSwitch) {
					await this.postEntity("peakshavingprotswitch", protSwitch);
					this.initialProtSwitch = protSwitch;
				}

				const protLimit = this.protLimit.trim();
				if (protLimit !== this.initialProtLimit) {
					await this.postEntity("peakshavingprotlimit", protLimit);
					this.initialProtLimit = protLimit;
				}

				const protSoc = this.protSoc.trim();
				if (protSoc !== this.initialProtSoc) {
					await this.postEntity("peakshavingprotsoc", protSoc);
					this.initialProtSoc = protSoc;
				}

				if (this.batteryType === "marstek") {
					const manualEntity = this.manualEntity.trim();
					if (manualEntity !== this.initialManualEntity) {
						await this.postEntity("peakshavingmanualentity", manualEntity);
						this.initialManualEntity = manualEntity;
					}

					const modeEntity = this.modeEntity.trim();
					if (modeEntity !== this.initialModeEntity) {
						await this.postEntity("peakshavingmodeentity", modeEntity);
						this.initialModeEntity = modeEntity;
					}

					const requestEntity = this.requestEntity.trim();
					if (requestEntity !== this.initialRequestEntity) {
						await this.postEntity("peakshavingrequestentity", requestEntity);
						this.initialRequestEntity = requestEntity;
					}

					const requestPowerEntity = this.requestPowerEntity.trim();
					if (requestPowerEntity !== this.initialRequestPowerEntity) {
						await this.postEntity("peakshavingrequestpowerentity", requestPowerEntity);
						this.initialRequestPowerEntity = requestPowerEntity;
					}

					// after the entities: switching hands back with the ones set
					if (this.marstekControl !== this.initialMarstekControl) {
						await api.post(`peakshavingmarstekcontrol/${this.marstekControl}`);
						this.initialMarstekControl = this.marstekControl;
					}
				}
				const windowSwitch = this.windowSwitch.trim();
				if (windowSwitch !== this.initialWindowSwitch) {
					await this.postEntity("peakshavingwindowswitch", windowSwitch);
					this.initialWindowSwitch = windowSwitch;
				}

				if (this.windowSource !== this.initialWindowSource) {
					await api.post(`peakshavingwindow/${this.windowSource}`);
					this.initialWindowSource = this.windowSource;
				}

				if (this.batteryTypeChanged) {
					await api.post(`peakshavingbatterytype/${this.batteryType}`);
					this.initialBatteryType = this.batteryType;
				}

				this.$emit("changed");
				this.$refs.modal.close();
			} catch (e) {
				// the backend rejects a non-number entity and an unreachable
				// target, so show that rather than closing on a dead setting
				this.error =
					e?.response?.data?.error ||
					e.message ||
					this.$t("config.peakshaving.entityInvalid");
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
