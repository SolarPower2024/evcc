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
				v-for="f in fields"
				:id="f.name"
				:key="f.name"
				:label="$t(`config.peakshaving.${f.text}Label`)"
				:help="$t(`config.peakshaving.${f.text}Help`)"
			>
				<input
					:id="f.name"
					v-model="values[f.name]"
					type="text"
					class="form-control"
					:placeholder="batteryType === 'marstek' ? f.marstek : f.byd"
					:data-testid="f.testid"
				/>
			</FormRow>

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
					:placeholder="windowPlaceholder"
					data-testid="peakshaving-window-switch"
				/>
			</FormRow>

			<SaveFooter cancel :saving="saving" :disabled="!changed" />
		</form>
	</GenericModal>
</template>

<script>
import GenericModal from "../Helper/GenericModal.vue";
import FormRow from "./FormRow.vue";
import SaveFooter from "./SaveFooter.vue";
import store from "@/store";
import api from "@/api";

// The entities of the controller: name is the key in the state and the input id.
const FIELDS = [
	{
		name: "peakShavingProtSwitch",
		text: "protSwitch",
		testid: "peakshaving-prot-switch",
		route: "peakshavingprotswitch",
		byd: "switch.evcc_peak_fronius_peak_shaving",
		marstek: "switch.marstek_venus_system_spitzenlastkappung",
	},
	{
		name: "peakShavingProtLimit",
		text: "protLimit",
		testid: "peakshaving-prot-limit",
		route: "peakshavingprotlimit",
		byd: "number.evcc_peak_fronius_limit",
		marstek: "number.marstek_venus_system_spitzenlastkappung_limit",
	},
	{
		name: "peakShavingProtSoc",
		text: "protSoc",
		testid: "peakshaving-prot-soc",
		route: "peakshavingprotsoc",
		byd: "number.evcc_peak_fronius_soc_threshold",
		marstek: "number.marstek_venus_system_spitzenlastkappung_soc_schwelle",
	},
];

const blankValues = () => Object.fromEntries(FIELDS.map((f) => [f.name, ""]));

// Switch, limit and soc threshold of the peak shaving controller in Home Assistant
// (Omnibattery for a Marstek, evcc Peak Fronius for a BYD) and the energy sensor
// metering the 15 minute window, who measures the window (evcc or the controller in
// Home Assistant) with its optional switch. The switch, the peak limit and the reserve soc are
// operating controls and live on the battery page.
export default {
	name: "PeakShavingModal",
	components: { FormRow, GenericModal, SaveFooter },
	emits: ["changed"],
	data() {
		return {
			saving: false,
			error: "",
			batteryType: "byd",
			initialBatteryType: "byd",
			fields: FIELDS,
			values: blankValues(),
			initial: blankValues(),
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
		protChanged() {
			return FIELDS.some((f) => this.values[f.name].trim() !== this.initial[f.name]);
		},
		windowChanged() {
			return (
				this.windowSource !== this.initialWindowSource ||
				this.windowSwitch.trim() !== this.initialWindowSwitch
			);
		},
		windowPlaceholder() {
			return this.batteryType === "marstek"
				? "switch.omnibattery_peak_window_15min_enabled"
				: "switch.evcc_peak_fronius_window";
		},
		changed() {
			return this.batteryTypeChanged || this.protChanged || this.windowChanged;
		},
		sourceText() {
			const source = store?.state?.peakShavingSource || "power";
			return this.$t(`config.peakshaving.source.${source}`);
		},
	},
	methods: {
		reset() {
			const values = blankValues();
			FIELDS.forEach((f) => (values[f.name] = store?.state?.[f.name] || ""));
			const batteryType = store?.state?.peakShavingBatteryType || "byd";
			const windowSource = store?.state?.peakShavingWindowSource || "evcc";
			const windowSwitch = store?.state?.peakShavingWindowSwitch || "";
			this.saving = false;
			this.error = "";
			this.values = { ...values };
			this.initial = { ...values };
			this.batteryType = batteryType;
			this.initialBatteryType = batteryType;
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
			// peak shaving cannot run without the three entities of the controller
			if (store?.state?.peakShaving && FIELDS.some((f) => !this.values[f.name].trim())) {
				this.error = this.$t("config.peakshaving.protRequired");
				return;
			}

			this.saving = true;
			this.error = "";

			try {
				// the entities first, the backend checks them; the type only changes
				// once they are accepted
				for (const f of FIELDS) {
					const entity = this.values[f.name].trim();
					if (entity !== this.initial[f.name]) {
						await this.postEntity(f.route, entity);
						this.initial[f.name] = entity;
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
