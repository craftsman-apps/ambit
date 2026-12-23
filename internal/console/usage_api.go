package console

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// GET /api/usage/summary and GET /api/usage/breakdown (#494). Both read ambit_calls_daily_v3 (usage_store.go), so a
// period is whole UTC days.

const (
	usageMaxDays   = 1100 // the longest period; the table is never older than evidence.retention
	usageDefTop    = 10
	usageMaxTop    = 100
	usageCostNote  = "Cost is an estimate at the current Model prices. Input tokens are priced at the input price; cache reads and cache writes at the Model's prices for them, or at the input price when the Model has none."
	usageNoSummary = "The usage summary table does not exist yet (the console creates it after the collector has created otel_logs). The answer is the old Usage answer: LLM requests and tokens per group and day."
)

var errUsageParam = errors.New("bad parameter")

func usageErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errUsageParam, fmt.Sprintf(format, a...))
}

// usageDay cuts a time to its UTC day.
func usageDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// usagePeriod reads the period as whole UTC days [from, to): from and to (the end is not included, as in Audit) or
// period=24h|7d|30d, never both. A time inside a day counts that whole day, because the summary is per day. 24h and
// 7d end with today: 24h is yesterday and today, 7d the last seven days. The default is 30d.
func usagePeriod(r *http.Request, now time.Time) (from, to time.Time, err error) {
	q := r.URL.Query()
	today := usageDay(now)
	if p := q.Get("period"); p != "" {
		if q.Get("from") != "" || q.Get("to") != "" {
			return from, to, usageErr("give period, or from and to, not both")
		}
		days, ok := map[string]int{"24h": 2, "7d": 7, "30d": 30}[p]
		if !ok {
			return from, to, usageErr("period is 24h, 7d or 30d")
		}
		return today.AddDate(0, 0, 1-days), today.AddDate(0, 0, 1), nil
	}
	if q.Get("from") == "" && q.Get("to") == "" {
		return today.AddDate(0, 0, -29), today.AddDate(0, 0, 1), nil
	}
	f, t, err := period(r)
	if err != nil {
		return from, to, usageErr("%v", err)
	}
	from, to = usageDay(f), usageDay(t.Add(-time.Nanosecond)).AddDate(0, 0, 1)
	if n := int(to.Sub(from).Hours() / 24); n > usageMaxDays {
		return from, to, usageErr("a period is at most %d days", usageMaxDays)
	}
	return from, to, nil
}

// usageFilter reads the filter with the checks of the Audit API: a pasted key is refused and never repeated, a key is
// a key ID, names have a length limit.
func usageFilter(q url.Values) (UsageFilter, error) {
	f := UsageFilter{Group: q.Get("group"), Email: q.Get("email"), Model: q.Get("model"), Server: q.Get("server"), Tool: q.Get("tool"),
		Outcome: q.Get("outcome"), Key: q.Get("key"), Agent: q.Get("agent"), Ingress: q.Get("ingress"),
		Identity: q.Get("identity"), Platform: q.Get("platform_declared")}
	// Every value of every filter is checked, so a pasted key in a repeated parameter is refused too.
	for _, name := range []string{"group", "email", "model", "server", "tool", "outcome", "key", "agent", "ingress", "identity", "platform_declared"} {
		if len(q[name]) > 1 {
			for _, v := range q[name] {
				if keyShaped.MatchString(v) {
					return f, errKeyValue
				}
			}
			return f, usageErr("give %s once", name)
		}
	}
	for _, v := range []string{f.Group, f.Email, f.Model, f.Server, f.Tool, f.Agent, f.Platform} {
		if keyShaped.MatchString(v) {
			return f, errKeyValue
		}
	}
	if !filterValue.MatchString(f.Agent) || !filterValue.MatchString(f.Platform) {
		return f, usageErr("agent and platform_declared are names (letters, digits, . _ -)")
	}
	if _, ok := identities[f.Identity]; !ok {
		return f, usageErr("identity is key, service-account or jwt")
	}
	if f.Ingress != "" && f.Ingress != "private" && f.Ingress != "public" {
		return f, usageErr("ingress is private or public")
	}
	for _, v := range []string{f.Group, f.Email, f.Model, f.Server, f.Tool} {
		if !callName(v) {
			return f, usageErr("group, email, model, server and tool are at most 200 characters, without control characters")
		}
	}
	if _, ok := outcomeColumn[f.Outcome]; !ok {
		return f, usageErr("outcome is allowed, refused, failed or would-refuse")
	}
	if f.Key != "" && !keyID.MatchString(f.Key) {
		return f, errKeyValue
	}
	return f, nil
}

// text is the filter as `name=value; ...` in the order of the Audit page, for the CSV header and for the answer.
func (f UsageFilter) text() string {
	var parts []string
	for _, p := range [][2]string{{"group", f.Group}, {"email", f.Email}, {"model", f.Model}, {"server", f.Server}, {"tool", f.Tool},
		{"outcome", f.Outcome}, {"key", f.Key}, {"agent", f.Agent}, {"ingress", f.Ingress}, {"identity", f.Identity}, {"platform_declared", f.Platform}} {
		if p[1] != "" {
			parts = append(parts, p[0]+"="+p[1])
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, "; ")
}

func (a *Audit) usagePrices(r *http.Request) map[string]v1.ModelPrice {
	if a.Prices == nil {
		return nil
	}
	return a.Prices(r.Context())
}

func usageBadRequest(w http.ResponseWriter, err error) {
	writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errUsageParam.Error()+": "))
}

func csvDate(t time.Time) string { return t.UTC().Format("2006-01-02") }

// writeUsageCSV writes the table as CSV with a header line that names the period, the filters and the counting start. It
// is one cell, so a spreadsheet shows it as a note above the columns.
func writeUsageCSV(w http.ResponseWriter, name, note string, header []any, rows [][]any) {
	var b strings.Builder
	line := func(cells []any) {
		for i, c := range cells {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(csvCell(c))
		}
		b.WriteString("\r\n")
	}
	line([]any{note})
	line(header)
	for _, r := range rows {
		line(r)
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.csv"`)
	_, _ = w.Write([]byte(b.String()))
}

func costCell(c *float64) string {
	if c == nil {
		return ""
	}
	return strconv.FormatFloat(*c, 'f', 6, 64)
}

func (u UsageFigures) csvCells() []any {
	return []any{u.Requests, u.Refused, u.Failed, u.WouldRefuse, u.InputTokens, u.OutputTokens, u.CachedInputTokens, u.DurationMs, u.UnpricedTokens, costCell(u.Cost), u.CallsWithoutCounts}
}

var usageCSVFigures = []any{"requests", "refused", "failed", "would_refuse", "input_tokens", "output_tokens", "cached_input_tokens", "duration_ms", "unpriced_tokens", "cost_usd", "calls_without_counts"}

// storeDown tells a missing table from a store that does not answer: the first is a note, the second a 502.
func (a *Audit) storeDown(r *http.Request) error {
	var one int
	return a.DB.QueryRowContext(r.Context(), "SELECT 1").Scan(&one)
}

// countedSince is the first day the summary counts. ok is false when the summary table does not exist yet (a note, not an
// error); a store that fails is err (a 502), as agentUse does (#574).
func (a *Audit) countedSince(r *http.Request) (since string, ok bool, err error) {
	cov, err := a.summaryCover(r.Context(), callsTable, callsView)
	var missing summaryMissing
	if errors.As(err, &missing) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return cov.Since.Format("2006-01-02"), true, nil
}

// usageSummary serves GET /api/usage/summary: totals, the daily series by kind and by model, the same for the
// previous period with compare=true, and "counted since". When the table does not exist it answers with the old Usage
// rows and summary: false.
func (a *Audit) usageSummary(w http.ResponseWriter, r *http.Request, _ Session) {
	q := r.URL.Query()
	from, to, err := usagePeriod(r, time.Now())
	if err != nil {
		usageBadRequest(w, err)
		return
	}
	f, err := usageFilter(q)
	if err != nil {
		usageBadRequest(w, err)
		return
	}
	compare := q.Get("compare") == "true"
	if v := q.Get("compare"); v != "" && v != "true" && v != "false" {
		writeErr(w, http.StatusBadRequest, "compare is true or false")
		return
	}
	csv := q.Get("format") == "csv"
	if v := q.Get("format"); v != "" && v != "csv" && v != "json" {
		writeErr(w, http.StatusBadRequest, "format is json or csv")
		return
	}
	prices := a.usagePrices(r)
	since, ok, err := a.countedSince(r)
	if err != nil {
		storeErr(w, err)
		return
	}
	if !ok {
		if csv {
			if err := a.storeDown(r); err != nil {
				storeErr(w, err)
				return
			}
			writeErr(w, http.StatusServiceUnavailable, usageNoSummary)
			return
		}
		if f.text() != "none" { // the old answer has no filters: it must not be shown as if it had been filtered
			if err := a.storeDown(r); err != nil {
				storeErr(w, err)
				return
			}
			writeErr(w, http.StatusServiceUnavailable, usageNoSummary+" It cannot be filtered, so no answer is given for these filters.")
			return
		}
		u, err := a.Usage(r.Context(), from, to, prices)
		if err != nil {
			storeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"summary": false, "note": usageNoSummary, "from": from, "to": to, "usage": u})
		return
	}
	days := int(to.Sub(from).Hours() / 24)
	prevFrom := from.AddDate(0, 0, -days)
	readFrom := from
	if compare {
		readFrom = prevFrom
	}
	rows, err := a.UsageRows(r.Context(), readFrom, to.AddDate(0, 0, -1), f)
	if err != nil {
		storeErr(w, err)
		return
	}
	cur := aggregateUsageRows(rows, csvDate(from), csvDate(to.AddDate(0, 0, -1)), prices)
	out := map[string]any{"summary": true, "from": from, "to": to, "days": days, "countedSince": since, "filters": f.text(),
		"totals": cur.Totals, "daily": cur.Daily, "models": cur.Models, "unpricedModels": cur.UnpricedModels, "costNote": usageCostNote}
	if compare {
		prev := aggregateUsageRows(rows, csvDate(prevFrom), csvDate(from.AddDate(0, 0, -1)), prices)
		out["previous"] = map[string]any{"from": prevFrom, "to": from, "totals": prev.Totals, "daily": prev.Daily, "models": prev.Models,
			"unpricedModels": prev.UnpricedModels}
	}
	if !csv {
		writeJSON(w, http.StatusOK, out)
		return
	}
	var table [][]any
	for _, d := range cur.Daily {
		table = append(table, append([]any{d.Day, d.Kind}, d.csvCells()...))
	}
	writeUsageCSV(w, "usage-"+csvDate(from)+"-"+csvDate(to.AddDate(0, 0, -1)),
		fmt.Sprintf("Usage by day and kind, %s to %s (UTC days, both included). Filters: %s. Counted since %s. %s", csvDate(from), csvDate(to.AddDate(0, 0, -1)), f.text(), since, usageCostNote),
		append([]any{"day", "kind"}, usageCSVFigures...), table)
}

// usageBreakdown serves GET /api/usage/breakdown?by=model|person|group|key|agent|ingress|server|tool: the top N rows by
// requests and one "Other" row for the rest, with the same period and filters as the summary.
func (a *Audit) usageBreakdown(w http.ResponseWriter, r *http.Request, _ Session) {
	q := r.URL.Query()
	by := q.Get("by")
	if _, ok := usageDims[by]; !ok {
		writeErr(w, http.StatusBadRequest, "by is model, person, group, key, agent, ingress, server or tool")
		return
	}
	from, to, err := usagePeriod(r, time.Now())
	if err != nil {
		usageBadRequest(w, err)
		return
	}
	f, err := usageFilter(q)
	if err != nil {
		usageBadRequest(w, err)
		return
	}
	top := usageDefTop
	if v := q.Get("top"); v != "" {
		if top, err = strconv.Atoi(v); err != nil || top < 1 || top > usageMaxTop {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("top is 1 to %d", usageMaxTop))
			return
		}
	}
	if v := q.Get("format"); v != "" && v != "csv" && v != "json" {
		writeErr(w, http.StatusBadRequest, "format is json or csv")
		return
	}
	since, ok, err := a.countedSince(r)
	if err != nil {
		storeErr(w, err)
		return
	}
	if !ok {
		if err := a.storeDown(r); err != nil {
			storeErr(w, err)
			return
		}
		writeErr(w, http.StatusServiceUnavailable, usageNoSummary)
		return
	}
	rows, err := a.UsageDimRows(r.Context(), by, from, to.AddDate(0, 0, -1), f)
	if err != nil {
		storeErr(w, err)
		return
	}
	res, names := aggregateBreakdown(rows, by, top, a.usagePrices(r))
	if q.Get("format") != "csv" {
		writeJSON(w, http.StatusOK, map[string]any{"by": by, "from": from, "to": to, "countedSince": since, "filters": f.text(), "top": top,
			"names": names, "rows": res, "costNote": usageCostNote})
		return
	}
	var table [][]any
	for _, b := range res {
		table = append(table, append([]any{b.Name, b.Server, boolCell(b.Other)}, b.csvCells()...))
	}
	writeUsageCSV(w, "usage-by-"+by+"-"+csvDate(from)+"-"+csvDate(to.AddDate(0, 0, -1)),
		fmt.Sprintf("Usage by %s, %s to %s (UTC days, both included). Filters: %s. Counted since %s. The top %d by requests, then Other. %s", by, csvDate(from), csvDate(to.AddDate(0, 0, -1)), f.text(), since, top, usageCostNote),
		append([]any{by, "server", "other"}, usageCSVFigures...), table)
}

func boolCell(b bool) string {
	if b {
		return "true"
	}
	return ""
}
