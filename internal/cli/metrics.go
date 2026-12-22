package cli

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

// The words for a figure that is missing. None of them may look like zero, which is a measurement.
const (
	noData       = "no data"
	notAvailable = "not available"
	queryFailed  = "query failed"
)

var chartNames = map[api.MetricChartId]string{
	api.MetricChartIdRequestRate:    "requests per second",
	api.MetricChartIdErrorShare:     "share of errors",
	api.MetricChartIdResponseTime:   "response time",
	api.MetricChartIdCpu:            "CPU",
	api.MetricChartIdMemory:         "memory",
	api.MetricChartIdTemporaryFiles: "temporary files",
	api.MetricChartIdCopies:         "running copies",
	api.MetricChartIdDatabaseSize:   "database size",
}

func (c *command) metricsCmd() *cobra.Command {
	var span, chart string
	var allApps bool
	cmd := &cobra.Command{
		Use: "metrics", Short: "Show traffic, errors, response times and resource use", Args: cobra.NoArgs,
		Long: `Show a project's traffic, errors, response times and resource use in one environment, for one app or for all of
them added up. Each line has its latest, lowest and highest value in the range; --chart shows every point of one chart.

A figure that is missing is never shown as 0:
  no data        nothing was recorded
  not available  the service does not measure this yet
  query failed   the figures could not be read this time; a shorter --range may work

With --output json these are the API's own "state" of each chart, "requests_total_state" and "error_share_state", and
null for a point or a total without a figure.
The figures are for display and are never used for charges.`,
		Example: `  berth metrics --project shop --env production --range 7d
  berth metrics --project shop --app web --env production --chart response_time`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, env, err := c.environmentTarget()
			if err != nil {
				return err
			}
			rng := api.MetricRange(span)
			if !rng.Valid() {
				return errors.New("--range must be 1h, 6h, 24h, 7d, 30d or 180d")
			}
			if chart != "" && !api.MetricChartId(chart).Valid() {
				return fmt.Errorf("--chart must be one of %s", strings.Join(chartIDs(), ", "))
			}
			params := &api.GetProjectMetricsParams{Range: &rng}
			if app := first(c.app, os.Getenv(envApp)); app != "" && !allApps {
				params.App = &app
			}
			client, err := c.client()
			if err != nil {
				return err
			}
			m, err := api.Do[api.ProjectMetrics](client.GetProjectMetrics(cmd.Context(), project, env, params))
			if err != nil {
				return err
			}
			if chart != "" {
				m.Charts = slices.DeleteFunc(m.Charts, func(x api.MetricChart) bool { return string(x.Id) != chart })
				if len(m.Charts) == 0 {
					return fmt.Errorf("the API has no chart %s", chart)
				}
				return c.show(m, func(w io.Writer) { printPoints(w, m, m.Charts[0]) })
			}
			return c.show(m, func(w io.Writer) { printMetrics(w, project, m) })
		},
	}
	c.appFlags(cmd)
	c.environmentFlag(cmd)
	cmd.Flags().StringVar(&span, "range", string(api.N24h), "how far back: 1h, 6h, 24h, 7d, 30d or 180d")
	cmd.Flags().StringVar(&chart, "chart", "", "every point of one chart: "+strings.Join(chartIDs(), ", "))
	cmd.Flags().BoolVar(&allApps, "all-apps", false, "add up every app, also when "+envApp+" is set")
	cmd.MarkFlagsMutuallyExclusive("app", "all-apps")
	return cmd
}

func chartIDs() []string {
	ids := []string{}
	for id := range chartNames {
		ids = append(ids, string(id))
	}
	slices.Sort(ids)
	return ids
}

func printMetrics(w io.Writer, project string, m api.ProjectMetrics) {
	about := "all apps of " + project + ", added up"
	if m.App != nil {
		about = *m.App
	}
	say(w, "%s in %s, last %s, read %s", about, m.Environment, m.Range, when(m.GeneratedAt))
	requests := total(m.RequestsTotal, m.RequestsTotalState, func(v float64) string { return "about " + number(v) })
	share := total(m.ErrorShare, m.ErrorShareState, func(v float64) string { return figure(v, api.MetricChartUnitShare) })
	say(w, "Requests: %s, answered with an error: %s\n", requests, share)

	rows := [][]string{}
	for _, ch := range m.Charts {
		if missing := missingFigures(ch); missing != "" {
			rows = append(rows, []string{chartName(ch.Id), "", missing, missing, missing, limitOf(ch)})
			continue
		}
		for _, s := range ch.Series {
			latest, lowest, highest := noData, noData, noData
			if n := len(s.Values); n > 0 {
				latest = point(s.Values[n-1], ch.Unit)
			}
			if known := measured(s.Values); len(known) > 0 {
				lowest, highest = figure(slices.Min(known), ch.Unit), figure(slices.Max(known), ch.Unit)
			}
			rows = append(rows, []string{chartName(ch.Id), string(s.Id), latest, lowest, highest, limitOf(ch)})
		}
	}
	table(w, "The API sent no charts.", []string{"CHART", "LINE", "LATEST", "LOWEST", "HIGHEST", "LIMIT"}, rows)
}

func printPoints(w io.Writer, m api.ProjectMetrics, ch api.MetricChart) {
	if missing := missingFigures(ch); missing != "" {
		say(w, "%s: %s", chartName(ch.Id), missing)
		return
	}
	header, rows := []string{"TIME"}, [][]string{}
	for _, s := range ch.Series {
		header = append(header, strings.ToUpper(string(s.Id)))
	}
	for i, at := range m.Timestamps {
		row := []string{when(at)}
		for _, s := range ch.Series {
			cell := noData
			if i < len(s.Values) {
				cell = point(s.Values[i], ch.Unit)
			}
			row = append(row, cell)
		}
		rows = append(rows, row)
	}
	table(w, chartName(ch.Id)+": "+noData, header, rows)
}

// total is one figure for the whole range, or why there is none.
func total(v *float64, state api.MetricTotalState, format func(float64) string) string {
	if v != nil {
		return format(*v)
	}
	switch state {
	case api.MetricTotalStateHasData, api.MetricTotalStateNoData:
		return noData
	case api.MetricTotalStateQueryFailed:
		return queryFailed
	}
	return string(state) // a state newer than this version
}

// missingFigures says why a chart has none, or "" when it has some.
func missingFigures(ch api.MetricChart) string {
	switch ch.State {
	case api.MetricChartStateHasData:
		if len(ch.Series) == 0 {
			return noData
		}
		return ""
	case api.MetricChartStateNoData:
		return noData
	case api.MetricChartStateNotAvailable:
		return notAvailable
	case api.MetricChartStateQueryFailed:
		return queryFailed
	}
	return string(ch.State) // a state newer than this version
}

func chartName(id api.MetricChartId) string { return first(chartNames[id], string(id)) }

func limitOf(ch api.MetricChart) string {
	if ch.Limit == nil {
		return "-"
	}
	return figure(*ch.Limit, ch.Unit)
}

func measured(values []*float64) []float64 {
	out := []float64{}
	for _, v := range values {
		if v != nil {
			out = append(out, *v)
		}
	}
	return out
}

func point(v *float64, unit api.MetricChartUnit) string {
	if v == nil {
		return noData
	}
	return figure(*v, unit)
}

func figure(v float64, unit api.MetricChartUnit) string {
	switch unit {
	case api.MetricChartUnitPerSecond:
		return number(v) + "/s"
	case api.MetricChartUnitShare:
		return number(v*100) + "%"
	case api.MetricChartUnitSeconds:
		if v < 1 {
			return number(v*1000) + " ms"
		}
		return number(v) + " s"
	case api.MetricChartUnitVcpu:
		return number(v) + " vCPU"
	case api.MetricChartUnitBytes:
		units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
		i := 0
		for ; math.Abs(v) >= 1024 && i < len(units)-1; i++ {
			v /= 1024
		}
		return number(v) + " " + units[i]
	}
	return number(v)
}

// number keeps three digits. Something small stays apart from zero.
func number(v float64) string {
	abs := math.Abs(v)
	switch {
	case v == 0:
		return "0"
	case abs < 0.001:
		return "<0.001"
	case abs >= 100:
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	s := strconv.FormatFloat(v, 'f', max(0, 2-int(math.Floor(math.Log10(abs)))), 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}
