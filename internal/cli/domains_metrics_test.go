package cli

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

// rows returns the cells of each line, which tabwriter parts with two spaces or more.
func rows(out string) map[string][]string {
	got := map[string][]string{}
	for _, l := range strings.Split(out, "\n") {
		cells := []string{}
		for _, c := range strings.Split(l, "  ") {
			if c = strings.TrimSpace(c); c != "" {
				cells = append(cells, c)
			}
		}
		if len(cells) > 1 {
			key := cells[0]
			if key == "CPU" {
				key += " " + cells[1]
			}
			got[key] = cells[1:]
		}
	}
	return got
}

func TestMetricsKeepMissingFiguresApartFromZero(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	args := []string{"metrics", "-p", "shop", "-e", "staging"}
	r := run(t, "", args)
	ok(t, r, "Requests: about 0, answered with an error: no data")
	got := rows(r.out)
	for chart, want := range map[string]string{
		"requests per second": "total|no data|0/s|1.5/s|-",
		"share of errors":     "no data|no data|no data|-",
		"response time":       "query failed|query failed|query failed|-",
		"CPU average":         "average|0 vCPU|0 vCPU|0 vCPU|2 vCPU",
		"CPU peak":            "peak|no data|no data|no data|2 vCPU",
		"database size":       "not available|not available|not available|-",
	} {
		if s := strings.Join(got[chart], "|"); s != want {
			t.Errorf("%s: got %s, want %s", chart, s, want)
		}
	}

	// JSON is the API's answer, field for field.
	r = run(t, "", append(args, "-o", "json"))
	ok(t, r, "")
	var sent, shown any
	if err := json.Unmarshal([]byte(metrics), &sent); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(r.out), &shown); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, shown) {
		t.Fatalf("the JSON changed on the way:\n%s", r.out)
	}
}

func TestMetricTotalsSayWhyTheyAreMissing(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	const had = `"requests_total":0,"requests_total_state":"has_data",
"error_share":null,"error_share_state":"no_data"`
	for totals, want := range map[string]string{
		`"requests_total":1200,"requests_total_state":"has_data","error_share":0,"error_share_state":"has_data"`:        "Requests: about 1200, answered with an error: 0%",
		`"requests_total":null,"requests_total_state":"no_data","error_share":null,"error_share_state":"no_data"`:       "Requests: no data, answered with an error: no data",
		`"requests_total":1200,"requests_total_state":"has_data","error_share":null,"error_share_state":"query_failed"`: "Requests: about 1200, answered with an error: query failed",
		`"requests_total":null,"requests_total_state":"query_failed","error_share":0.5,"error_share_state":"has_data"`:  "Requests: query failed, answered with an error: 50%",
	} {
		body := strings.Replace(metrics, had, totals, 1)
		if body == metrics {
			t.Fatal("the fake metrics have other totals than this test replaces")
		}
		f.on("getProjectMetrics", answer{0, body})
		ok(t, run(t, "", []string{"metrics", "-p", "shop", "-e", "staging"}), want)
	}
	if got := total(nil, "a_newer_state", number); got != "a_newer_state" {
		t.Fatalf("got %q", got)
	}
}

func TestMetricsOfOneChart(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	args := func(more ...string) []string {
		return append([]string{"metrics", "-p", "shop", "-e", "staging"}, more...)
	}
	r := run(t, "", args("--chart", "request_rate"))
	ok(t, r, "TOTAL")
	lines := strings.Split(strings.TrimSpace(r.out), "\n")
	if len(lines) != 4 || !strings.HasSuffix(lines[1], "  0/s") || !strings.HasSuffix(lines[2], "  1.5/s") || !strings.HasSuffix(lines[3], "  no data") {
		t.Fatalf("got\n%s", r.out)
	}
	for chart, want := range map[string]string{
		"error_share": "share of errors: no data", "response_time": "response time: query failed", "database_size": "database size: not available",
	} {
		ok(t, run(t, "", args("--chart", chart)), want)
	}
	r = run(t, "", args("--chart", "response_time", "-o", "json"))
	var m api.ProjectMetrics
	if err := json.Unmarshal([]byte(r.out), &m); err != nil || len(m.Charts) != 1 || m.Charts[0].State != api.MetricChartStateQueryFailed {
		t.Fatalf("got %v\n%s", err, r.out)
	}
	fails(t, run(t, "", args("--chart", "nope")), "--chart must be one of")
	fails(t, run(t, "", args("--range", "2h")), "--range must be")
	fails(t, run(t, "", args("--chart", "memory")), "no chart memory")
	f.on("getProjectMetrics", answer{502, apiError("monitoring_unreachable", "The monitoring did not answer.")})
	fails(t, run(t, "", args()), "did not answer")
}

func TestMetricsChooseTheApp(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	t.Setenv(envProject, "shop")
	t.Setenv(envEnvironment, "staging")
	ok(t, run(t, "", []string{"metrics"}), "")
	t.Setenv(envApp, "web")
	ok(t, run(t, "", []string{"metrics", "--range", "7d"}), "")
	ok(t, run(t, "", []string{"metrics", "--all-apps"}), "")
	for i, want := range []string{"range=24h", "range=7d&app=web", "range=24h"} {
		if got := f.calls("getProjectMetrics")[i].path; !strings.HasSuffix(got, "/metrics?"+want) {
			t.Errorf("asked %s, want %s", got, want)
		}
	}
}

func TestNumbers(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		unit api.MetricChartUnit
		want string
	}{
		{0, api.MetricChartUnitShare, "0%"}, {0.000001, api.MetricChartUnitShare, "<0.001%"}, {0.0123, api.MetricChartUnitShare, "1.23%"},
		{0.999999, api.MetricChartUnitShare, "100%"}, {1, api.MetricChartUnitShare, "100%"},
		{0.0254, api.MetricChartUnitSeconds, "25.4 ms"}, {2.5, api.MetricChartUnitSeconds, "2.5 s"},
		{536870912, api.MetricChartUnitBytes, "512 MiB"}, {0, api.MetricChartUnitBytes, "0 B"}, {1536, api.MetricChartUnitBytes, "1.5 KiB"},
		{2, api.MetricChartUnitCopies, "2"}, {10, api.MetricChartUnitCopies, "10"}, {12345.6, api.MetricChartUnitPerSecond, "12346/s"},
	} {
		if got := figure(tc.v, tc.unit); got != tc.want {
			t.Errorf("figure(%v, %s) = %q, want %q", tc.v, tc.unit, got, tc.want)
		}
	}
}

func TestDomains(t *testing.T) {
	f := newFake(t)
	signedIn(t, f)
	r := run(t, "", with("domains", "list"))
	ok(t, r, "Say why.")

	// The refused request has the same name; the one that waits is the one to withdraw.
	ok(t, run(t, "", with("domains", "remove", "api.example.com")), "Removed")
	if got := f.calls("removeOutboundDomain")[0].path; !strings.HasSuffix(got, "/domains/"+id1) {
		t.Fatalf("removed %s", got)
	}
	fails(t, run(t, "", with("domains", "remove", id2)), "no approved or requested domain")

	f.on("addOutboundDomain", answer{0, strings.Replace(domain, `"pending","preapproved":false`, `"approved","allowed_domain":"api.example.com","preapproved":true`, 1)})
	ok(t, run(t, "", with("domains", "add", "api.example.com")), "web may reach api.example.com from staging")
	if got := f.calls("addOutboundDomain")[0].body; got != `{"domain":"api.example.com"}` {
		t.Fatalf("sent %s", got)
	}
	f.on("addOutboundDomain", answer{422, apiError("reason_required", "Say why the app needs it.")})
	fails(t, run(t, "", with("domains", "add", "api.example.com")), "Say why")

	// No way out at all is not the same as nothing refused.
	f.on("listBlockedDomains", answer{0, `{"proxy":false,"items":[]}`}, answer{0, `{"proxy":true,"items":[]}`})
	ok(t, run(t, "", with("domains", "blocked")), "cannot reach the internet")
	ok(t, run(t, "", with("domains", "blocked")), "Nothing was refused recently.")
}
