package console

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
)

// scriptDB is a database/sql database whose answers a test writes: query returns the rows of a query, exec runs a statement.
type scriptDB struct {
	mu    sync.Mutex
	log   []string // every statement, in order
	query func(q string) ([][]driver.Value, error)
	exec  func(q string) error
}

func (d *scriptDB) open() *sql.DB { return sql.OpenDB(d) }

func (d *scriptDB) Connect(context.Context) (driver.Conn, error) { return scriptConn{d}, nil }
func (d *scriptDB) Driver() driver.Driver                        { return nil }
func (d *scriptDB) statements() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.log, "\n")
}

type scriptConn struct{ d *scriptDB }

func (scriptConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (scriptConn) Close() error                        { return nil }
func (scriptConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }
func (c scriptConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.d.mu.Lock()
	c.d.log = append(c.d.log, q)
	c.d.mu.Unlock()
	rows, err := c.d.query(q)
	if err != nil {
		return nil, err
	}
	return &scriptRows{rows: rows}, nil
}
func (c scriptConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.d.mu.Lock()
	c.d.log = append(c.d.log, q)
	c.d.mu.Unlock()
	return driver.RowsAffected(0), c.d.exec(q)
}

type scriptRows struct {
	rows [][]driver.Value
	i    int
}

func (r *scriptRows) Columns() []string {
	n := 1
	if len(r.rows) > 0 {
		n = len(r.rows[0])
	}
	cols := make([]string, n)
	for i := range cols {
		cols[i] = "c"
	}
	return cols
}
func (r *scriptRows) Close() error { return nil }
func (r *scriptRows) Next(dest []driver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}

const dropRefused = "code: 359, message: Table or Partition in otel.ambit_capture_v1 was not dropped. Reason: The size (60.00 GB) is greater than the limit (50.00 GB) (max_partition_size_to_drop)"

// #792: ClickHouse refuses DROP PARTITION for a partition over max_partition_size_to_drop. The expiry then deletes the rows with the
// synchronous ALTER ... DELETE, and the partitions that could be dropped are dropped.
func TestDeleteRowsFallsBackToDeleteWhenTheDropIsRefused(t *testing.T) {
	left := uint64(5) // rows of the window until the DELETE ran
	d := &scriptDB{
		query: func(q string) ([][]driver.Value, error) {
			if strings.Contains(q, "system.parts") {
				return [][]driver.Value{{"p-big"}, {"p-small"}}, nil
			}
			if strings.Contains(q, "system.mutations") {
				return [][]driver.Value{{uint64(0)}}, nil // no unfinished DELETE
			}
			return [][]driver.Value{{left}}, nil // count()
		},
		exec: func(q string) error {
			switch {
			case strings.Contains(q, "DROP PARTITION ID 'p-big'"):
				return errors.New(dropRefused)
			case strings.Contains(q, "DELETE WHERE"):
				left = 0
			case strings.Contains(q, "DROP PARTITION ID 'p-small'"):
				left -= 2
			}
			return nil
		},
	}
	db := d.open()
	defer db.Close()
	if err := (ClickHouseCaptureStore{DB: db}).DeleteRows(context.Background(), "cw-1"); err != nil {
		t.Fatal(err)
	}
	log := d.statements()
	for _, want := range []string{"DROP PARTITION ID 'p-big'", "DROP PARTITION ID 'p-small'", "ALTER TABLE " + capture.CaptureTable + " DELETE WHERE `window` = ? SETTINGS mutations_sync = 2"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in\n%s", want, log)
		}
	}
	if left != 0 {
		t.Fatalf("%d rows left", left)
	}
}

// A drop that fails and a DELETE that fails too: the error names both, so the expiry is tried again and the log says why.
func TestDeleteRowsReportsTheDropAndTheDeleteWhenBothFail(t *testing.T) {
	d := &scriptDB{
		query: func(q string) ([][]driver.Value, error) {
			if strings.Contains(q, "system.parts") {
				return [][]driver.Value{{"p-big"}}, nil
			}
			if strings.Contains(q, "system.mutations") {
				return [][]driver.Value{{uint64(0)}}, nil
			}
			return [][]driver.Value{{uint64(3)}}, nil
		},
		exec: func(q string) error {
			if strings.Contains(q, "DROP PARTITION") {
				return errors.New(dropRefused)
			}
			return errors.New("the mutation timed out")
		},
	}
	db := d.open()
	defer db.Close()
	err := (ClickHouseCaptureStore{DB: db}).DeleteRows(context.Background(), "cw-1")
	if err == nil || !strings.Contains(err.Error(), "max_partition_size_to_drop") || !strings.Contains(err.Error(), "the mutation timed out") {
		t.Fatalf("%v", err)
	}
}

// #913: while an unfinished DELETE of the window exists in system.mutations, no second one is submitted, and the expiry treats it as "not yet", not as a
// failure.
func TestDeleteRowsDoesNotSubmitASecondDeleteWhileOneRuns(t *testing.T) {
	d := &scriptDB{
		query: func(q string) ([][]driver.Value, error) {
			switch {
			case strings.Contains(q, "system.parts"):
				return nil, nil
			case strings.Contains(q, "system.mutations"):
				return [][]driver.Value{{uint64(1)}}, nil // an unfinished DELETE of this window
			}
			return [][]driver.Value{{uint64(7)}}, nil // rows are still there
		},
		exec: func(string) error { return nil },
	}
	db := d.open()
	defer db.Close()
	err := (ClickHouseCaptureStore{DB: db}).DeleteRows(context.Background(), "cw-1")
	if !errors.Is(err, ErrDeleteRunning) {
		t.Fatalf("%v, want ErrDeleteRunning", err)
	}
	if strings.Contains(d.statements(), "DELETE WHERE") {
		t.Fatalf("a second DELETE was submitted:\n%s", d.statements())
	}
}

// A window with no partitions (nothing was stored) and a window whose drops all worked need no DELETE.
func TestDeleteRowsWithNothingLeftDoesNotDelete(t *testing.T) {
	for _, ids := range [][][]driver.Value{nil, {{"p1"}}} {
		d := &scriptDB{
			query: func(q string) ([][]driver.Value, error) {
				if strings.Contains(q, "system.parts") {
					return ids, nil
				}
				return [][]driver.Value{{uint64(0)}}, nil
			},
			exec: func(string) error { return nil },
		}
		db := d.open()
		if err := (ClickHouseCaptureStore{DB: db}).DeleteRows(context.Background(), "cw-1"); err != nil {
			t.Fatal(err)
		}
		db.Close()
		if strings.Contains(d.statements(), "DELETE WHERE") {
			t.Fatalf("a DELETE ran with no rows left:\n%s", d.statements())
		}
	}
}

// #794 (5): the expiry waits longer after each failure in a row (at least its normal minute, at most 5 minutes) and logs the first failure
// and the longest wait only.
func TestExpiryRetryBacksOff(t *testing.T) {
	var waits []time.Duration
	var logged []int
	for failed := 1; failed <= 10; failed++ {
		w, logIt := expiryRetry(failed)
		waits = append(waits, w)
		if logIt {
			logged = append(logged, failed)
		}
	}
	for i, w := range waits {
		if w < time.Minute || w > 5*time.Minute || (i > 0 && w < waits[i-1]) {
			t.Fatalf("waits: %v", waits)
		}
	}
	if waits[0] != time.Minute || waits[9] != 5*time.Minute {
		t.Fatalf("waits: %v", waits)
	}
	if logged[0] != 1 || len(logged) < 2 || logged[1] < 6 {
		t.Fatalf("logged after failures %v of %v", logged, waits)
	}
}

// #839: the receiver and the console count a row the same way, from the one constant: 32 bytes besides the sealed bytes (the receiver's side is
// TestServerCountsARowAtItsSealedBytesAndRowCost in internal/capture).
func TestRowCostIsOneConstantOf32(t *testing.T) {
	if capture.RowCost != 32 {
		t.Fatalf("RowCost = %d", capture.RowCost)
	}
	if q := heldSQL(); !strings.Contains(q, "sum(length(sealed)) + 32 * count()") {
		t.Fatalf("the console counts another cost for a row: %s", q)
	}
}

// Review: an erasure of a person does not queue a second DELETE while one of that person's rows is not done; it waits, then deletes.
func TestEraseSubjectWaitsForARunningDeleteOfThePerson(t *testing.T) {
	old := mutationPoll
	mutationPoll = time.Millisecond
	defer func() { mutationPoll = old }()
	looks := 0
	d := &scriptDB{
		query: func(q string) ([][]driver.Value, error) {
			if strings.Contains(q, "system.mutations") {
				looks++
				if looks < 3 {
					return [][]driver.Value{{uint64(1)}}, nil // a DELETE of this person is not done
				}
				return [][]driver.Value{{uint64(0)}}, nil
			}
			return [][]driver.Value{{uint64(4)}}, nil
		},
		exec: func(string) error {
			if looks < 3 {
				t.Errorf("a DELETE was submitted while another one ran (after %d looks)", looks)
			}
			return nil
		},
	}
	db := d.open()
	defer db.Close()
	if _, _, err := (ClickHouseCaptureStore{DB: db}).EraseSubject(context.Background(), "0102030405060708090a0b0c0d0e0f10"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.statements(), "DELETE WHERE subject_hash") {
		t.Fatalf("no DELETE was submitted:\n%s", d.statements())
	}
}
