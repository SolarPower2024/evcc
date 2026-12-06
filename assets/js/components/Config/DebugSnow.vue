<template>
	<div class="mb-4" data-testid="debug-snow">
		<h6>{{ $t("config.lmdebug.snow.title") }}</h6>
		<p class="mb-2">{{ $t("config.lmdebug.snow.description") }}</p>
		<p class="fw-bold mb-2" data-testid="debug-snow-state">{{ stateText }}</p>

		<div class="d-flex gap-2 flex-wrap mb-2">
			<button
				type="button"
				class="btn btn-outline-secondary"
				:disabled="busy || snowCover"
				data-testid="debug-snow-on"
				@click="setCover(true)"
			>
				{{ $t("config.lmdebug.snow.on") }}
			</button>
			<button
				type="button"
				class="btn btn-outline-secondary"
				:disabled="busy"
				data-testid="debug-snow-off"
				@click="setCover(false)"
			>
				{{ $t("config.lmdebug.snow.off") }}
			</button>
		</div>

		<div class="form-check form-switch mb-1">
			<input
				id="debug-snow-auto"
				class="form-check-input"
				type="checkbox"
				role="switch"
				:checked="auto"
				:disabled="busy"
				data-testid="debug-snow-auto"
				@change="setAuto"
			/>
			<label class="form-check-label" for="debug-snow-auto">
				{{ $t("config.lmdebug.snow.auto") }}
			</label>
		</div>
		<p
			v-if="auto && !available"
			class="text-warning small mb-0"
			data-testid="debug-snow-nodata"
		>
			{{ $t("config.lmdebug.snow.noData") }}
		</p>
		<p v-if="error" class="text-danger mb-0" data-testid="debug-snow-error">{{ error }}</p>
	</div>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import api from "@/api";
import store from "@/store";

// Custom extension: snow on pv in Konfiguration → System → Debug, see
// core/site_snow.go and core/site_snow_auto.go. The buttons act once, the
// detection goes on afterwards (snow it counted does not count again).
export default defineComponent({
	name: "DebugSnow",
	data() {
		return { busy: false, error: "" };
	},
	computed: {
		snowCover(): boolean {
			return !!store.state?.snowCover;
		},
		byAuto(): boolean {
			return !!store.state?.snowCoverAuto;
		},
		// on by default, the key is only set when it is off
		auto(): boolean {
			return !store.state?.snowAutoOff;
		},
		// the detection needs the location of an Open-Meteo solar forecast
		available(): boolean {
			return !!store.state?.snowAutoAvailable;
		},
		stateText(): string {
			if (!this.snowCover) return this.$t("config.lmdebug.snow.stateFree");
			return this.$t(
				this.byAuto ? "config.lmdebug.snow.stateAuto" : "config.lmdebug.snow.stateHand"
			);
		},
	},
	methods: {
		async call(url: string, input?: HTMLInputElement) {
			this.busy = true;
			this.error = "";
			try {
				await api.post(url);
			} catch (err) {
				const res = err as { response?: { data?: { error?: string } }; message?: string };
				if (input) input.checked = this.auto;
				this.error = res?.response?.data?.error || res?.message || "";
			}
			this.busy = false;
		},
		setCover(on: boolean) {
			return this.call(`snowcover/${on}`);
		},
		setAuto(e: Event) {
			const input = e.target as HTMLInputElement;
			return this.call(`snowauto/${input.checked}`, input);
		},
	},
});
</script>
