package console

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// TestPress is one press of a console test button (docs/maintainers/console-test-key.md): the record sendTestRecord writes, with
// the presses the console refused before it made a key. Like the refusal records it has no jwt.email, so no query of gateway
// calls counts it.
type TestPress struct {
	Time       time.Time `json:"time"`
	Actor      string    `json:"actor"`
	Role       string    `json:"role"`
	Object     string    `json:"object"` // "server/crm" or "model/gpt"
	Action     string    `json:"action"` // "list" or "call"
	Tool       string    `json:"tool"`
	Outcome    string    `json:"outcome"`
	Reason     string    `json:"reason"`
	KeyID      string    `json:"keyId"`
	KeyDeleted string    `json:"keyDeleted"`
	Suppressed int       `json:"suppressed"`
}

const testPressesSQL = `SELECT Timestamp, LogAttributes['ambit.actor'], LogAttributes['ambit.actor.role'], LogAttributes['ambit.test.object'],
       LogAttributes['ambit.test.action'], LogAttributes['ambit.test.tool'], LogAttributes['ambit.test.outcome'], LogAttributes['ambit.test.reason'],
       LogAttributes['ambit.test.key_id'], LogAttributes['ambit.test.key_deleted'], toUInt32OrZero(LogAttributes['ambit.refusal.suppressed'])
FROM otel_logs
WHERE LogAttributes['ambit.kind'] = 'console-test'
  AND Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND ({email:String} = '' OR lower(LogAttributes['ambit.actor']) = lower({email:String}))
ORDER BY Timestamp DESC
LIMIT {limit:UInt32}`

// TestPresses lists the presses in [from, to), newest first. A non-empty email keeps the ones of that person.
func (a *Audit) TestPresses(ctx context.Context, email string, from, to time.Time, limit int) ([]TestPress, error) {
	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"email": strings.TrimSpace(email),
		"from": from.UTC().Format("2006-01-02 15:04:05.000000000"), "to": to.UTC().Format("2006-01-02 15:04:05.000000000"),
		"limit": fmt.Sprint(limit)}))
	rows, err := a.DB.QueryContext(ctx, testPressesSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TestPress{}
	for rows.Next() {
		var p TestPress
		var suppressed uint32
		if err := rows.Scan(&p.Time, &p.Actor, &p.Role, &p.Object, &p.Action, &p.Tool, &p.Outcome, &p.Reason, &p.KeyID, &p.KeyDeleted, &suppressed); err != nil {
			return nil, err
		}
		p.Suppressed = int(suppressed)
		out = append(out, p)
	}
	return out, rows.Err()
}
