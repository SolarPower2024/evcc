<template>
	<div v-if="snowCover" class="snow mt-2 text-muted small" data-testid="snow-hint">
		{{ $t("snowCover.hint") }}
	</div>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import store from "@/store";

// Custom extension: a note under the solar chart while snow on pv is on (detected
// or set by hand, see core/site_snow.go): the forecast counts as 0 then. Setting it
// by hand and the detection are in the debug dialog (DebugSnow.vue).
export default defineComponent({
	name: "SnowCoverSwitch",
	computed: {
		snowCover(): boolean {
			return !!store.state?.snowCover;
		},
	},
});
</script>
