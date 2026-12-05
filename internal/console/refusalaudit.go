package console

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/craftsman-apps/ambit/internal/refusal"
)

// Refusal is one refused request that is not a gateway call (internal/refusal): a refused OAuth sign-in, consent or token
// request, a console API request refused for its role, a refused device sign-in, a refused key or agent creation.
type Refusal struct {
	Time       time.Time `json:"time"`
	Area       string    `json:"area"`
	Reason     string    `json:"reason"`
	Actor      string    `json:"actor"`
	Role       string    `json:"role"`
	Route      string    `json:"route"`
	Status     int       `json:"status"`
	Agent      string    `json:"agent"`
	Grant      string    `json:"grant"`
	Client     string    `json:"client"`
	Source     string    `json:"source"`
	Suppressed int       `json:"suppressed"`
}

// refusalsSelect reads the refusal records of a period, optionally of one person; scanRefusal reads one row of it. Like the
// app records they have no jwt.email, so no query of gateway calls counts them.
const refusalsSelect = `SELECT Timestamp, LogAttributes['ambit.refusal.area'], LogAttributes['ambit.refusal'], LogAttributes['ambit.actor'],
       LogAttributes['ambit.actor.role'], LogAttributes['ambit.refusal.route'], toUInt16OrZero(LogAttributes['ambit.refusal.status']),
       LogAttributes['ambit.agent'], LogAttributes['ambit.grant_id'], LogAttributes['ambit.refusal.client'], LogAttributes['ambit.refusal.source'],
       toUInt32OrZero(LogAttributes['ambit.refusal.suppressed'])
FROM otel_logs
WHERE ` + refusalsWhere

// refusalsWhere keeps the refusal records of the period [from, to), of one person when email is not empty. The export's row count uses it too.
const refusalsWhere = `LogAttributes['ambit.kind'] = '` + refusal.Kind + `'
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND ({email:String} = '' OR lower(LogAttributes['ambit.actor']) = lower({email:String}))`

var refusalsSQL = refusalsSelect + `
ORDER BY Timestamp DESC
LIMIT {limit:UInt32}`

const evidenceRefusalsSQL = refusalsSelect + `
ORDER BY Timestamp`

var refusalsHeader = []string{"time", "area", "reason", "actor", "role", "route", "status", "agent", "grant_id", "client", "source", "suppressed_before"}

func scanRefusal(rows *sql.Rows) (Refusal, error) {
	var r Refusal
	var status uint16
	var suppressed uint32
	if err := rows.Scan(&r.Time, &r.Area, &r.Reason, &r.Actor, &r.Role, &r.Route, &status, &r.Agent, &r.Grant, &r.Client, &r.Source, &suppressed); err != nil {
		return r, err
	}
	r.Status, r.Suppressed = int(status), int(suppressed)
	return r, nil
}

// Refusals lists the refusals in [from, to), newest first. A non-empty email keeps the ones of that person.
func (a *Audit) Refusals(ctx context.Context, email string, from, to time.Time, limit int) ([]Refusal, error) {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": strings.TrimSpace(email),
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000"),
		"limit": fmt.Sprint(limit)}))
	rows, err := a.DB.QueryContext(ctx, refusalsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Refusal{}
	for rows.Next() {
		r, err := scanRefusal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
