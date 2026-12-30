package handlers

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

type settingsRepo struct {
	*fakePatrimonyRepo
	settings map[string]string
}

func (f *settingsRepo) GetSettings(context.Context) (map[string]string, error) {
	return f.settings, nil
}
func (f *settingsRepo) UpsertSetting(_ context.Context, k, v string) error {
	f.settings[k] = v
	return nil
}
func TestSettings(t *testing.T) {
	repo := &settingsRepo{newFakePatrimonyRepo(), map[string]string{}}
	for _, body := range []string{`{"tax_regime":"is","vat_rate":"1.01"}`, `{"tax_regime":"bnc"}`, `{"x":"1"}`, `{"vat_rate":"NaN"}`, `{"csg_rate":"-1"}`} {
		rec := httptest.NewRecorder()
		SettingsHandler(repo)(rec, httptest.NewRequest("PATCH", "/", strings.NewReader(body)))
		if rec.Code != 400 || len(repo.settings) != 0 {
			t.Fatal(rec.Body)
		}
	}
	for _, method := range []string{"PATCH", "GET"} {
		rec := httptest.NewRecorder()
		SettingsHandler(repo)(rec, httptest.NewRequest(method, "/", strings.NewReader(`{"tax_regime":"is","vat_rate":"0","csg_rate":"1"}`)))
		if rec.Code != 200 || decodeData[map[string]string](t, rec.Body.Bytes())["tax_regime"] != "is" {
			t.Fatal(rec.Body)
		}
	}
}
