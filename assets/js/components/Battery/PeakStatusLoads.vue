<template>
	<section data-testid="peak-status-loads">
		<h6 class="section-title">{{ $t("lmoverview.loads") }}</h6>
		<p v-if="optimizerLoads" class="small evcc-gray mb-2" data-testid="lm-optimizer-hint">
			{{ $t("lmoverview.optimizerHint") }}
		</p>
		<div class="table-responsive">
			<table class="table table-sm align-middle mb-0">
				<tbody>
					<tr v-for="l in loads" :key="l.name" :data-testid="`lm-load-${l.name}`">
						<td class="name">
							<span class="d-inline-flex align-items-center">
								{{ l.battery ? $t("lmoverview.battery") : l.title || l.name }}
								<shopicon-regular-lock
									v-if="l.protected && l.state === 'shed'"
									size="s"
									class="evcc-gray lock"
									:title="$t('lmoverview.protected')"
								></shopicon-regular-lock>
								<!-- custom: the optimizer decides, load management limits, see core/site_lm_status.go -->
								<span
									v-if="l.optimizer"
									class="badge rounded-pill text-bg-light ms-1"
									data-testid="lm-optimizer-badge"
									>{{ $t("lmoverview.optimizer") }}</span
								>
							</span>
						</td>
						<td class="text-end text-nowrap">{{ fmt.w(l.power) }}</td>
						<td class="text-end">
							<span class="pill" :class="`pill-${loadTone(l)}`">{{
								stateText(l)
							}}</span>
						</td>
					</tr>
				</tbody>
			</table>
		</div>
	</section>
</template>

<script lang="ts">
import { defineComponent } from "vue";
import "@h2d2/shopicons/es/regular/lock";
import store from "@/store";
import peakFormat from "./peakFormat";
import type { LmLoadStatus } from "@/types/evcc-lm";
import { loadStateText, loadTone, sortedLoads } from "./peakDialog";

// Custom extension: the loads of the load management with their state, in the
// peak shaving dialog (PeakStatusModal.vue), see core/site_lm_status.go
export default defineComponent({
	name: "PeakStatusLoads",
	mixins: [peakFormat],
	computed: {
		loads(): LmLoadStatus[] {
			return sortedLoads(store.state.lmStatus?.loads);
		},
		// the optimizer decides some of the loads, load management limits them
		optimizerLoads(): boolean {
			return this.loads.some((l) => l.optimizer);
		},
	},
	methods: {
		loadTone,
		stateText(l: LmLoadStatus): string {
			return loadStateText(l, this.tr, this.fmt, (iso) => this.fmtHourMinute(new Date(iso)));
		},
	},
});
</script>

<style scoped src="./peakDialog.css"></style>
<style scoped>
/* a long name breaks at its syllables, not in the middle of a word */
.name {
	min-width: 6rem;
	hyphens: auto;
}
.lock {
	vertical-align: -2px;
	margin-left: 0.25rem;
}
</style>
