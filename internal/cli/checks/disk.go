package checks

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// diskSQL reads the volume and the size of each daily partition of the two tables that grow with calls (otel_logs
// is partitioned by toDate(Timestamp), ambit_steps_v1 by toYYYYMMDD(ts)); the day is normalized to YYYYMMDD. "ttl" is the
// retention that the table really has: the collector sets it when it creates otel_logs and nothing changes it later, so a changed
// evidence.retention does not reach an existing table. "today" is the
// server's UTC day, so the CLI's clock and time zone do not matter. The summary table ambit_calls_daily_v3 is small and
// has no daily partition: it counts in the disk use, not in the daily growth.
const diskSQL = `SELECT 'disk', toString(total_space), toString(free_space) FROM system.disks WHERE name = 'default'
UNION ALL SELECT 'today', formatDateTime(now('UTC'), '%Y%m%d'), '0'
UNION ALL SELECT 'ttl', extract(engine_full, 'toIntervalDay\\((\\d+)\\)'), '0' FROM system.tables WHERE database = currentDatabase() AND name = 'otel_logs'
UNION ALL SELECT 'day', replaceAll(partition, '-', ''), toString(sum(bytes_on_disk)) FROM system.parts
WHERE active AND database = currentDatabase() AND table IN ('otel_logs', 'ambit_steps_v1') GROUP BY replaceAll(partition, '-', '')`

const minHistoryDays = 2 // complete days of data before the growth is trusted

// h9Disk: the chart's ClickHouse volume will not fill before the retention ends.
func h9Disk(ctx context.Context, e *Env) Result {
	const src = "values and live objects"
	_, all, err := e.values()
	if err != nil {
		return e.valuesUnknown("values")
	}
	if !boolean(all, "evidence.enabled") {
		return res(NA, "values", "evidence.enabled is false: no audit data, so no disk to project")
	}
	if h := str(all, "evidence.clickhouse.external.host"); h != "" {
		return res(NA, "values", "external ClickHouse %s: the CLI cannot read its disk; watch the storage of that service (docs/install.md, ClickHouse disk size)", h)
	}
	ret, err := time.ParseDuration(str(all, "evidence.retention"))
	if err != nil || ret < 24*time.Hour {
		return res(Unknown, "values", "evidence.retention is not a duration of at least 24h")
	}
	if e.Exec == nil {
		return res(Unknown, src, "the CLI cannot run a query here, so the disk was not projected")
	}
	cmd := []string{"sh", "-c", `clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --database "$CLICKHOUSE_DB" --query "$1"`, "sh", diskSQL}
	outp, err := e.Exec(ctx, "app.kubernetes.io/name=ambit-clickhouse", cmd)
	if err != nil { // the error text is not printed: it comes from the pod and could hold anything
		if denied(err) {
			return res(Unknown, src, "cannot create pods/exec in %s, so the disk was not projected", e.Namespace).
				next("ask for access to run a query in the ClickHouse pod; the Usage and Audit pages do not show the disk")
		}
		return res(Unknown, src, "ClickHouse did not answer the disk query")
	}
	d, err := parseDisk(outp)
	if err != nil {
		return res(Unknown, src, "ClickHouse answered something the CLI cannot read as disk use (%v)", err)
	}
	days, note := int(math.Ceil(ret.Hours()/24)), ""
	if d.ttlDays > 0 && d.ttlDays != days { // what the table does counts, not what the values say
		days, note = d.ttlDays, fmt.Sprintf("; the table otel_logs keeps %d days, evidence.retention says %d", d.ttlDays, int(math.Ceil(ret.Hours()/24)))
	}
	r := projectDisk(d, days)
	if r.Status == Warn || r.Status == Pass {
		r.Message += note
	}
	return r
}

type diskDay struct {
	age   int // days before today (0 is today)
	bytes float64
}

type diskUse struct {
	total, free float64
	ttlDays     int // the TTL of otel_logs in days; 0 when ClickHouse did not say
	days        []diskDay
}

func parseDisk(s string) (diskUse, error) {
	var d diskUse
	today := ""
	byDay := map[string]float64{}
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) != 3 {
			return d, fmt.Errorf("a line has %d fields", len(f))
		}
		switch f[0] {
		case "disk":
			var e1, e2 error
			d.total, e1 = strconv.ParseFloat(f[1], 64)
			d.free, e2 = strconv.ParseFloat(f[2], 64)
			if e1 != nil || e2 != nil {
				return d, fmt.Errorf("the disk size is not a number")
			}
		case "today":
			today = f[1]
		case "ttl":
			d.ttlDays, _ = strconv.Atoi(f[1])
		case "day":
			n, err := strconv.ParseFloat(f[2], 64)
			if err != nil || n < 0 {
				return d, fmt.Errorf("a partition size is not a number")
			}
			byDay[f[1]] += n
		}
	}
	if d.total <= 0 || d.free < 0 || d.free > d.total {
		return d, fmt.Errorf("the disk reports %.0f bytes with %.0f free", d.total, d.free)
	}
	t0, err := time.Parse("20060102", today)
	if err != nil {
		return d, fmt.Errorf("no date from the server")
	}
	for k, n := range byDay {
		t, err := time.Parse("20060102", k)
		if err != nil {
			return d, fmt.Errorf("a partition has no date")
		}
		d.days = append(d.days, diskDay{age: int(t0.Sub(t).Hours() / 24), bytes: n})
	}
	sort.Slice(d.days, func(i, j int) bool { return d.days[i].age < d.days[j].age })
	return d, nil
}

// projectDisk is the decision. The disk fills when its use passes its size. From now on each day adds the recent ingest
// rate (the mean of the last 7 complete days) and each day removes the partitions that pass the retention (ClickHouse drops
// whole day partitions: ttl_only_drop_parts). With less history than the retention nothing has expired yet; with more, the
// oldest days leave as new ones arrive, so a store full of old data close to expiry does not warn.
// ponytail: today's partial day and the unpartitioned summary table are taken as constant; a rate that changes fast needs a longer window.
func projectDisk(d diskUse, retention int) Result {
	const src = "values and live objects"
	if retention > 36500 {
		retention = 36500
	}
	if d.free <= 0 {
		return res(Warn, src, "the disk is full (%s of %s used)", human(d.total-d.free), human(d.total)).next(diskNext)
	}
	oldest := 0
	for _, x := range d.days {
		oldest = max(oldest, x.age)
	}
	if oldest < minHistoryDays {
		return res(NA, src, "not enough audit data to estimate the growth (needs %d full days, has %d)", minHistoryDays, oldest)
	}
	window, sum := min(oldest, 7), 0.0
	for _, x := range d.days {
		if x.age >= 1 && x.age <= window {
			sum += x.bytes
		}
	}
	rate := sum / float64(window)
	if rate <= 0 {
		return res(NA, src, "no audit data arrived in the last %d days, so the growth cannot be estimated", window)
	}
	used := d.total - d.free
	facts := fmt.Sprintf("%s of %s used, about %s a day", human(used), human(d.total), human(rate))
	expire := make([]float64, retention+2) // expire[t]: bytes of the partitions that leave on day t
	for _, x := range d.days {
		expire[min(max(retention-x.age+1, 1), retention+1)] += x.bytes
	}
	for t, u := 1, used; t <= retention; t++ {
		u += rate
		if u >= d.total { // the day's new data counts before its expiry: ClickHouse drops a part some time after its TTL passes
			return res(Warn, src, "the disk fills in %d days; retention is %d days (%s)", t, retention, facts).next(diskNext)
		}
		u -= expire[t]
	}
	return res(Pass, src, "the disk does not fill within the retention of %d days (%s)", retention, facts)
}

const diskNext = "raise evidence.clickhouse.storage or lower evidence.retention (sizing table: docs/install.md, ClickHouse disk size)"

func human(b float64) string {
	for _, u := range []string{"B", "KiB", "MiB", "GiB"} {
		if b < 1024 {
			return fmt.Sprintf("%.1f %s", b, u)
		}
		b /= 1024
	}
	return fmt.Sprintf("%.1f TiB", b)
}
