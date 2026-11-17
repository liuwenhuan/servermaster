package actions

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/billing"
)

func TestBillingRatesRefreshAndView(t *testing.T) {
	env, host, _ := testEnv(t)
	r := bsRegistry(env)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls++
		fmt.Fprint(w, `{"amount":1.0,"base":"CNY","date":"2026-11-16","rates":{"USD":0.125,"EUR":0.1}}`)
	}))
	defer srv.Close()
	env.Core.Billing.FxSources = []billing.FxSource{{ID: "frankfurter", Name: "Frankfurter (ECB)", URL: srv.URL + "/latest?base=%s"}}
	env.Core.Billing.HTTP = func() *http.Client { return srv.Client() }

	if _, err := bsCall(t, r, "billing.set", `{"server":"web-1","price":5,"currency":"USD","cycle_months":1,"next_due":"2030-01-01"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := bsCall(t, r, "billing.config_set", `{"base":"CNY","rates":{"EUR":8}}`); err != nil {
		t.Fatal(err)
	}
	reloads := host.Reloads
	m, err := bsCall(t, r, "billing.rates_refresh", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || host.Reloads == reloads || m["auto_rates"] != true || m["fetched_at"] == nil || m["data_date"] != "2026-11-16" {
		t.Errorf("refresh: calls %d data %v", calls, m)
	}
	m, err = bsCall(t, r, "billing.rates", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	rates, _ := m["rates"].([]any)
	got := map[string]map[string]any{}
	for _, x := range rates {
		e := x.(map[string]any)
		got[e["currency"].(string)] = e
	}
	// USD fetched (1/0.125 = 8), EUR manual (8 overrides the fetched 10).
	if got["USD"]["rate"] != float64(8) || got["USD"]["origin"] != "auto" || got["USD"]["source"] != "Frankfurter (ECB)" ||
		got["EUR"]["rate"] != float64(8) || got["EUR"]["origin"] != "manual" {
		t.Errorf("rates %v", got)
	}
	rep, err := bsCall(t, r, "billing.report", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	by, _ := rep["by_currency"].([]any)
	if rep["monthly_total"] != float64(40) || len(by) != 1 || by[0].(map[string]any)["monthly_base"] != float64(40) {
		t.Errorf("report %v", rep)
	}

	// Off: the assistant may turn it off; the fetched rates are then unused and USD is missing.
	if _, err := bsCall(t, r, "billing.config_set", `{"auto_rates":false}`); err != nil {
		t.Fatal(err)
	}
	if m, _ := bsCall(t, r, "billing.config_get", `{}`); m["auto_rates"] != false {
		t.Errorf("config_get %v", m)
	}
	if rep, _ := bsCall(t, r, "billing.report", `{}`); fmt.Sprint(rep["missing_rates"]) != "[USD]" {
		t.Errorf("missing %v", rep["missing_rates"])
	}
	if _, err := bsCall(t, r, "settings.set", `{"key":"billing.fx_auto","value":"true"}`); err != nil {
		t.Errorf("settings.set fx_auto: %v", err)
	}
	if !env.Core.Billing.AutoRates(t.Context()) {
		t.Error("settings.set did not turn it on")
	}

	// A failing source: the error comes back, the old rates stay.
	srv.Close()
	if _, err := bsCall(t, r, "billing.rates_refresh", `{}`); err == nil {
		t.Error("want an error from a closed source")
	}
	if m, _ := bsCall(t, r, "billing.rates", `{}`); m["last_error"] == nil || len(m["rates"].([]any)) != 2 {
		t.Errorf("after failure %v", m)
	}
}
