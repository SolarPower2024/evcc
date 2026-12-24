package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readRepoFile(t *testing.T, name string) string {
	t.Helper()

	b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(name)))
	require.NoError(t, err)
	return string(b)
}

// TestGridFeeZonesHook pins what the split grid tariff relies on in evcc's
// PropertyField: the fork's branch comes before evcc's generic zones branch
// (which is also true for this param), and the param and the zone keys the
// form writes are the ones the template reads.
func TestGridFeeZonesHook(t *testing.T) {
	field := readRepoFile(t, "assets/js/components/Config/PropertyField.vue")

	fork := strings.Index(field, "<GridFeeZonesField")
	evcc := strings.Index(field, "<PropertyZonesField")
	require.NotEqual(t, -1, fork)
	require.NotEqual(t, -1, evcc)
	assert.Less(t, fork, evcc, "the grid fee branch has to come first")
	assert.Contains(t, field, `property === 'gridfeeZones'`)
	assert.Contains(t, field, `return this.type === "Zones"`, "evcc's zones branch the hook precedes")

	tmpl := readRepoFile(t, "templates/definition/tariff/fixed-netz.yaml")
	assert.Contains(t, tmpl, "name: gridfeeZones\n    type: zones")
	for _, key := range []string{".mode", ".value", ".days", ".hours", ".months"} {
		assert.Contains(t, tmpl, key, "template reads zone key")
	}

	form := readRepoFile(t, "assets/js/components/Config/GridFeeZoneForm.vue")
	save := form[strings.Index(form, "convertFromUiZone(uiZone: UiZone)"):]
	save = save[:strings.Index(save, "handleSave()")]
	for _, key := range []string{"mode: uiZone.mode", "				value,", "days: this.formatWeekdaysToString", "months: this.formatMonthsToString", "hours: isAllDay"} {
		assert.Contains(t, save, key, "form writes zone key")
	}
}

// TestGridFeeZonesExtend pins what the grid fee components take over from evcc's
// zone field and summary by extending them
func TestGridFeeZonesExtend(t *testing.T) {
	field := readRepoFile(t, "assets/js/components/Config/PropertyZonesField.vue")
	for _, s := range []string{"<PropertyZoneForm", "<PropertyZoneSummary", "v-for=\"(zone, index) in modelValue\"", "editIndex", "@click=\"addZone\"", "removeZone(index: number)", "startEdit(index: number)", "@cancel=\"cancelEdit\"", "data-testid=\"property-zone\"", "components: { PropertyZoneSummary, PropertyZoneForm }"} {
		assert.Contains(t, field, s, "evcc's zones field")
	}

	summary := readRepoFile(t, "assets/js/components/Config/PropertyZoneSummary.vue")
	for _, s := range []string{"{{ formattedPrice }}", "formattedConstraints()", "currency: {", "zone: {"} {
		assert.Contains(t, summary, s, "evcc's zone summary")
	}

	// extending needs the options api
	assert.NotContains(t, field, "<script setup")
	assert.NotContains(t, summary, "<script setup")

	// the ui checks find the fork's field by the test id on the hook
	assert.Contains(t, readRepoFile(t, "assets/js/components/Config/PropertyField.vue"), `data-testid="gridfee-zones"`)
	assert.Contains(t, readRepoFile(t, "assets/js/components/Config/GridFeeZonesField.vue"), "extends: PropertyZonesField")
	assert.Contains(t, readRepoFile(t, "assets/js/components/Config/GridFeeZoneSummary.vue"), "extends: PropertyZoneSummary")
}

// TestGridFeeI18n keeps the fork's texts in both languages
func TestGridFeeI18n(t *testing.T) {
	for _, lang := range []string{"de", "en"} {
		s := readRepoFile(t, "i18n/"+lang+".json")
		for _, key := range []string{"\"lmgridfee\"", "\"modeAbs\"", "\"modePct\"", "\"summaryPct\"", "\"pctResult\"", "\"pctRange\"", "\"timeSame\"", "\"valueAbs\"", "\"valuePct\""} {
			assert.Contains(t, s, key, lang)
		}
	}
}

// TestGridFeeTemplateChoice pins what the template choice in TariffModal relies on:
// evcc's "fixed" stays the template existing tariffs were saved with, the split
// template sits behind it in the generic list and both exist as templates.
func TestGridFeeTemplateChoice(t *testing.T) {
	modal := readRepoFile(t, "assets/js/components/Config/TariffModal.vue")

	fixed := strings.Index(modal, "\"fixed\",\n")
	split := strings.Index(modal, "\"fixed-netz\", // custom")
	require.NotEqual(t, -1, fixed, "evcc's generic list starts with fixed")
	assert.Less(t, fixed, split)
	assert.Contains(t, modal, "return defaultPriceTemplate(this.tariffType)")

	for _, name := range []string{"fixed", "fixed-netz"} {
		_, err := os.Stat(filepath.Join("..", "templates", "definition", "tariff", name+".yaml"))
		assert.NoError(t, err, name)
	}

	// the zone hint reads the entered grid fee from DeviceModalBase.values
	assert.Contains(t, modal, `ref="lmBase"`)
	assert.Contains(t, modal, "?.values?.gridfee")
	base := readRepoFile(t, "assets/js/components/Config/DeviceModal/DeviceModalBase.vue")
	assert.Contains(t, base, "values: { ...this.initialValues } as DeviceValues")
	assert.Contains(t, base, "this.values = device.config")

	helper := readRepoFile(t, "assets/js/utils/lmGridTariff.ts")
	assert.Contains(t, helper, `SPLIT_TEMPLATE = "fixed-netz"`)
	assert.Contains(t, helper, `tariffType === "grid"`, "only grid import gets the split template")
}
