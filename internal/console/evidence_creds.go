package console

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// What the console makes so that only Ambit's own senders write audit records, and the collector writes with a user that can only
// insert (the chart never renders a secret, GitOps rule 6):
//
//	Secret ambit-otel-collector-token       key token: the bearer token that the collector's OTLP receiver asks for. The gateways
//	                                        (an AgentgatewayPolicy), the guard, the controller, the console and the sign-in service send it.
//	Secret ambit-otel-collector-clickhouse  key password: the password of the ClickHouse user ambit_collector, written first, before any SQL;
//	                                        key ready: written last, after the SQL below succeeded. The collector reads both and does not
//	                                        start without them, so it never writes as the new user while a view still runs with the
//	                                        inserting user's rights.
const (
	CollectorTokenSecret      = "ambit-otel-collector-token"
	CollectorClickHouseSecret = "ambit-otel-collector-clickhouse"
	CollectorClickHouseUser   = "ambit_collector"
)

// viewSecurity is the clause of every materialized view that the console creates: the view runs with the rights of the user that
// made it (the console's), not with those of the user that inserts into otel_logs (the collector's, which can only insert).
const viewSecurity = "DEFINER = CURRENT_USER SQL SECURITY DEFINER"

// EnsureCollectorToken makes the collector's bearer token once (40 random characters). Replicas that start together read the one that won.
func EnsureCollectorToken(ctx context.Context, kube kubernetes.Interface, ns string) error {
	sec, err := createOrGet(ctx, kube, ns, CollectorTokenSecret, map[string][]byte{"token": []byte(randomPassword(40))})
	if err != nil {
		return err
	}
	if len(sec.Data["token"]) == 0 { // an empty token would let the collector accept a call with an empty token
		return fmt.Errorf("%s has no token: delete the Secret and the console makes a new one", CollectorTokenSecret)
	}
	return nil
}

// createOrGet creates the Secret with data, or reads the one that exists (also when another replica made it a moment ago).
func createOrGet(ctx context.Context, kube kubernetes.Interface, ns, name string, data map[string][]byte) (*corev1.Secret, error) {
	secrets := kube.CoreV1().Secrets(ns)
	sec, err := secrets.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		sec, err = secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, Data: data}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			sec, err = secrets.Get(ctx, name, metav1.GetOptions{})
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return sec, nil
}

// EnsureCollectorClickHousePassword makes the collector user's password once and returns it.
func EnsureCollectorClickHousePassword(ctx context.Context, kube kubernetes.Interface, ns string) (string, error) {
	sec, err := createOrGet(ctx, kube, ns, CollectorClickHouseSecret, map[string][]byte{"password": []byte(randomPassword(40))})
	if err != nil {
		return "", err
	}
	if len(sec.Data["password"]) == 0 {
		return "", fmt.Errorf("%s has no password: delete the Secret and the console makes a new one", CollectorClickHouseSecret)
	}
	return string(sec.Data["password"]), nil
}

// EnsureCollectorAccess makes the password (all replicas agree on it before any SQL runs), runs step with it, and only when step
// succeeded writes the key "ready" that the collector waits for. step is safe to run again; it runs at every start.
func EnsureCollectorAccess(ctx context.Context, kube kubernetes.Interface, ns string, step func(ctx context.Context, password string) error) error {
	password, err := EnsureCollectorClickHousePassword(ctx, kube, ns)
	if err != nil {
		return err
	}
	if err := step(ctx, password); err != nil {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		secrets := kube.CoreV1().Secrets(ns)
		sec, err := secrets.Get(ctx, CollectorClickHouseSecret, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if string(sec.Data["password"]) != password {
			return fmt.Errorf("%s has another password than the one that was set in ClickHouse; the next try sets it", CollectorClickHouseSecret)
		}
		if len(sec.Data["ready"]) > 0 {
			return nil
		}
		sec.Data["ready"] = []byte("1")
		_, err = secrets.Update(ctx, sec, metav1.UpdateOptions{})
		return err
	})
}

// RunCollectorAccess calls EnsureCollectorAccess with the SQL of CollectorAccessSQL until it succeeds, retrying every wait. It does
// not depend on otel_logs: on a fresh install the collector creates that table, and it starts only after this has finished.
func RunCollectorAccess(ctx context.Context, kube kubernetes.Interface, ns string, db *sql.DB, database string, wait time.Duration) {
	step := func(ctx context.Context, password string) error {
		return CollectorAccessSQL(ctx, db, database, password)
	}
	for ctx.Err() == nil {
		err := EnsureCollectorAccess(ctx, kube, ns, step)
		if err == nil {
			slog.Info("the collector's ClickHouse user is ready", "user", CollectorClickHouseUser)
			return
		}
		slog.Warn("the collector's ClickHouse user is not ready yet; the collector waits for it", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

// viewInfo is a materialized view of the database: its name and the statement that created it, as system.tables stores it.
type viewInfo struct{ Name, Create string }

// ListViews returns every materialized view of the connection's database, not only the ones this code knows (a view of an earlier
// revision runs with the inserting user's rights too).
func ListViews(ctx context.Context, db *sql.DB) ([]viewInfo, error) {
	rows, err := db.QueryContext(ctx, "SELECT name, create_table_query FROM system.tables WHERE database = currentDatabase() AND engine = 'MaterializedView' ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list the materialized views: %w", err)
	}
	defer rows.Close()
	var out []viewInfo
	for rows.Next() {
		var v viewInfo
		if err := rows.Scan(&v.Name, &v.Create); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ownViews are the summary views that this code makes. Their definer must be the console's user of today: when an external ClickHouse's
// console user changes (external.user), the views that name the old user would fail for the collector's inserts.
var ownViews = map[string]bool{llmView: true, compressView: true, classifierView: true, stepsView: true, callsView: true}

var definerRE = regexp.MustCompile(`DEFINER = (\S+) SQL SECURITY DEFINER`)

// storedDefiner is the user that the statement of a view names as its definer, or "" when it names none.
func storedDefiner(create string) string {
	m := definerRE.FindStringSubmatch(create)
	if m == nil {
		return ""
	}
	return strings.Trim(m[1], "`'\"")
}

// viewSecuritySQL is one ALTER for each view that has no SQL SECURITY DEFINER, and for each view of this code whose definer is not the
// console's current user. A view of another origin that names another definer is left alone (viewsOfAnotherDefiner lists it).
func viewSecuritySQL(views []viewInfo, current string) []string {
	var out []string
	for _, v := range views {
		switch {
		case !strings.Contains(v.Create, "SQL SECURITY DEFINER"):
			out = append(out, "ALTER TABLE "+quoteIdent(v.Name)+" MODIFY "+viewSecurity)
		case ownViews[v.Name] && storedDefiner(v.Create) != "" && storedDefiner(v.Create) != current:
			out = append(out, "ALTER TABLE "+quoteIdent(v.Name)+" MODIFY "+viewSecurity)
		}
	}
	return out
}

// viewsOfAnotherDefiner names the views that this code does not make and that run as another user than the console's.
func viewsOfAnotherDefiner(views []viewInfo, current string) []string {
	var out []string
	for _, v := range views {
		if d := storedDefiner(v.Create); !ownViews[v.Name] && d != "" && d != current {
			out = append(out, v.Name+" (definer "+d+")")
		}
	}
	return out
}

// SecureViews makes every materialized view of the database run with its owner's rights, and moves the views of this code to the
// console's current user. It returns the names of the views it could not change, with the first error.
func SecureViews(ctx context.Context, db *sql.DB) (failed []string, err error) {
	views, err := ListViews(ctx, db)
	if err != nil {
		return nil, err
	}
	var current string
	if err := db.QueryRowContext(ctx, "SELECT currentUser()").Scan(&current); err != nil {
		return nil, fmt.Errorf("current user: %w", err)
	}
	for _, v := range views {
		stmts := viewSecuritySQL([]viewInfo{v}, current)
		if len(stmts) == 0 {
			continue
		}
		if _, xerr := db.ExecContext(ctx, stmts[0]); xerr != nil {
			failed = append(failed, v.Name)
			if err == nil {
				err = fmt.Errorf("%s: %w", stmts[0], xerr)
			}
		}
	}
	if other := viewsOfAnotherDefiner(views, current); len(other) > 0 {
		slog.Error("these views run as another ClickHouse user than the console's; if that user is gone or has lost its rights, the collector's inserts into otel_logs fail: change their definer yourself", "console_user", current, "views", other)
	}
	return failed, err
}

// collectorUserSQL creates the collector's user and gives it the only rights it needs (checked on ClickHouse 26.3 for collector
// 0.167.0 with create_schema: true): CREATE DATABASE on the database (the exporter runs CREATE DATABASE IF NOT EXISTS at its start,
// also when it exists; it cannot create another database), and CREATE TABLE and INSERT on otel_logs. No SELECT: it cannot read back.
func collectorUserSQL(database, password string) []string {
	pw := "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(password) + "'"
	db := quoteIdent(database)
	return []string{
		"CREATE USER IF NOT EXISTS " + CollectorClickHouseUser + " IDENTIFIED WITH sha256_password BY " + pw,
		"ALTER USER " + CollectorClickHouseUser + " IDENTIFIED WITH sha256_password BY " + pw, // the Secret's value, at every start
		"GRANT CREATE DATABASE ON " + db + ".* TO " + CollectorClickHouseUser,
		"GRANT CREATE TABLE, INSERT ON " + db + ".`otel_logs` TO " + CollectorClickHouseUser,
	}
}

// CollectorAccessSQL is the SQL step of the bundled ClickHouse, in this order: the views first, then the user. The user can only
// insert, so an insert that fired a view that still runs with its rights would fail; the collector starts as this user only after
// the step has succeeded (key ready).
func CollectorAccessSQL(ctx context.Context, db *sql.DB, database, password string) error {
	if _, err := SecureViews(ctx, db); err != nil {
		return err
	}
	for _, q := range collectorUserSQL(database, password) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", strings.SplitN(q, " BY ", 2)[0], err) // never the password
		}
	}
	return nil
}

// quoteIdent quotes a ClickHouse identifier.
func quoteIdent(s string) string {
	return "`" + strings.NewReplacer(`\`, `\\`, "`", "\\`").Replace(s) + "`"
}

// RunViewSecurity is the step for an external ClickHouse, where Ambit cannot make users: it makes the views run with their owner's
// rights, so that a collector user that can only insert (evidence.clickhouse.external.collector.user) fills them. It waits until
// ClickHouse answers and then tries each view once. A view that cannot be changed (the console's user lacks the right, or the server
// is too old) is logged by name: as an error when a separate collector user is set (its inserts into that view fail, and the
// failed inserts are counted and alerted), as a warning otherwise.
func RunViewSecurity(ctx context.Context, db *sql.DB, separateCollectorUser bool, wait time.Duration) {
	for ctx.Err() == nil {
		failed, err := SecureViews(ctx, db)
		switch {
		case err == nil:
			return
		case len(failed) == 0: // the list did not come: ClickHouse is not ready
			slog.Warn("cannot list the materialized views yet", "err", err)
		case separateCollectorUser:
			slog.Error("these views do not run with their owner's rights, so the collector's separate ClickHouse user cannot fill them: see docs/install.md (external ClickHouse)", "views", failed, "err", err)
			return
		default:
			slog.Warn("these views do not run with their owner's rights; a separate collector user (evidence.clickhouse.external.collector.user) would not fill them", "views", failed, "err", err)
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}
