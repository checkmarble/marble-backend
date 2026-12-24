package sargen

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// The readiness of the settings is the rule of StartGeneration.
func TestSettingsReadiness_CompleteMatchesStartGeneration(t *testing.T) {
	complete := genCompleteSettings()
	with := func(mut func(m map[string]string)) map[string]string {
		m := genCompleteSettings()
		mut(m)
		return m
	}
	cases := []struct {
		name         string
		values       map[string]string
		complete     bool
		wantMissing  string
		wantInvalid  string
		wantGenerate bool
	}{
		{name: "empty", values: map[string]string{}, complete: false, wantMissing: "organisme.libelle"},
		{name: "partial", values: map[string]string{"declarant.coordonnees.nom": "Dupont"}, complete: false, wantMissing: "organisme.libelle"},
		{name: "invalid required", values: with(func(m map[string]string) { m["organisme.adresse.pays"] = "X" }),
			complete: false, wantInvalid: "organisme.adresse.pays"},
		{name: "blocking non-required stored value", values: with(func(m map[string]string) { m["unknown.path"] = "x" }),
			complete: true},
		{name: "blank optional group", values: with(func(m map[string]string) {
			m["contact.coordonnees.nom"], m["contact.coordonnees.tel"] = "", " "
		}), complete: true},
		{name: "partly filled optional group", values: with(func(m map[string]string) { m["contact.coordonnees.nom"] = "Martin" }),
			complete: false, wantMissing: "contact.coordonnees.tel"},
		{name: "complete", values: complete, complete: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uc, f := newTestUsecase(t)
			genSetSettings(f, tc.values)
			declId := createFresh(t, uc, f).Declaration.Id
			genAnalyse(t, uc, f, declId)
			genSelect(t, uc, f, declId, "t1")

			ready, err := uc.SettingsReadiness(f.Ctx, tracfinFamily, tc.values)
			require.NoError(t, err)
			assert.Equal(t, tc.complete, ready.Complete)
			if tc.wantMissing != "" {
				assert.Contains(t, ready.Missing, core.Path(tc.wantMissing))
			}
			if tc.wantInvalid != "" {
				assert.Contains(t, ready.Invalid, core.Path(tc.wantInvalid))
			}

			_, err = uc.StartGeneration(f.Ctx, declId)
			refusedForSettings := false
			var ie *IssuesError
			if errors.As(err, &ie) {
				for _, i := range ie.SarIssues() {
					refusedForSettings = refusedForSettings ||
						i.Code == CodePreconditionSettingMissing || i.Code == CodePreconditionSettingInvalid
				}
			}
			assert.Equal(t, tc.complete, !refusedForSettings, "complete <=> StartGeneration not refused for settings (err: %v)", err)
		})
	}
}
