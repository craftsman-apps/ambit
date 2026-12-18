package console

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// FX14-b and FX14-c: what the console makes for the collector (the token Secret, the collector's ClickHouse user and its gate).
// Tests of design sections 2.10 and 3.8.

// 3.8 Unit: every CREATE MATERIALIZED VIEW the stores run has DEFINER = CURRENT_USER SQL SECURITY DEFINER. The first test looks at the
// statements that the DDL functions return; the second reads the source files, so a new view in a new place cannot miss the clause.
func TestEveryViewStatementHasSQLSecurityDefiner(t *testing.T) {
	var stmts []string
	stmts = append(stmts, summaryDDL(30)...)
	stmts = append(stmts, callsDDL(30)...)
	stmts = append(stmts, stepsDDL(30, "2026-01-01 00:00:00.000000000")...)
	views := 0
	for _, s := range stmts {
		if !strings.Contains(s, "CREATE MATERIALIZED VIEW") {
			continue
		}
		views++
		if !strings.Contains(s, "DEFINER = CURRENT_USER SQL SECURITY DEFINER") {
			t.Errorf("a view statement has no SQL SECURITY DEFINER:\n%.200s", s)
		}
	}
	if views != 5 {
		t.Errorf("found %d view statements, want 5 (the Usage view, the steps view and three Savings views): update this test", views)
	}
}

func TestNoSourceFileCreatesAViewWithoutSQLSecurity(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, m := range regexp.MustCompile("CREATE MATERIALIZED VIEW").FindAllStringIndex(src, -1) {
			end := min(len(src), m[1]+160)
			found++
			if w := src[m[1]:end]; !strings.Contains(w, "viewSecurity") && !strings.Contains(w, "SQL SECURITY DEFINER") {
				t.Errorf("%s: CREATE MATERIALIZED VIEW without SQL SECURITY DEFINER near %q", f, w)
			}
		}
	}
	if found == 0 {
		t.Error("no CREATE MATERIALIZED VIEW found in the sources: the scan is blind")
	}
}

// 3.8 Unit: the start step builds the right SQL for a list of views from system.tables: every view that has no SQL SECURITY DEFINER
// is altered, also a view with a name this code does not know (a view of a former revision); one that has it is left alone.
func TestViewSecuritySQLCoversEveryViewWithoutTheClause(t *testing.T) {
	views := []viewInfo{
		{Name: "ambit_steps_v1_mv", Create: "CREATE MATERIALIZED VIEW otel.ambit_steps_v1_mv TO otel.ambit_steps_v1 AS SELECT 1"},
		{Name: "ambit_calls_daily_v3_mv", Create: "CREATE MATERIALIZED VIEW otel.ambit_calls_daily_v3_mv TO otel.t DEFINER = ambit SQL SECURITY DEFINER AS SELECT 1"},
		{Name: "ambit_old_revision_mv", Create: "CREATE MATERIALIZED VIEW otel.ambit_old_revision_mv TO otel.old AS SELECT 1"},
		{Name: "weird`name", Create: "CREATE MATERIALIZED VIEW otel.`weird\\`name` TO otel.t AS SELECT 1"},
	}
	got := viewSecuritySQL(views, "ambit")
	want := []string{
		"ALTER TABLE `ambit_steps_v1_mv` MODIFY DEFINER = CURRENT_USER SQL SECURITY DEFINER",
		"ALTER TABLE `ambit_old_revision_mv` MODIFY DEFINER = CURRENT_USER SQL SECURITY DEFINER",
		"ALTER TABLE `weird\\`name` MODIFY DEFINER = CURRENT_USER SQL SECURITY DEFINER",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("statements:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(viewSecuritySQL(nil, "ambit")) != 0 {
		t.Error("no views must give no statements")
	}
}

// L2: the console's ClickHouse user changes (external.user): the views of this code that name the old user are moved to the new one, a view of
// another origin is left alone and listed, and a view that already names the current user needs no statement.
func TestViewSecuritySQLMovesOwnViewsToTheCurrentUser(t *testing.T) {
	views := []viewInfo{
		{Name: callsView, Create: "CREATE MATERIALIZED VIEW db." + callsView + " TO db.t DEFINER = old_user SQL SECURITY DEFINER AS SELECT 1"},
		{Name: stepsView, Create: "CREATE MATERIALIZED VIEW db." + stepsView + " TO db.t DEFINER = `new_user` SQL SECURITY DEFINER AS SELECT 1"},
		{Name: "customer_mv", Create: "CREATE MATERIALIZED VIEW db.customer_mv TO db.t DEFINER = report SQL SECURITY DEFINER AS SELECT 1"},
	}
	got := viewSecuritySQL(views, "new_user")
	want := []string{"ALTER TABLE `" + callsView + "` MODIFY DEFINER = CURRENT_USER SQL SECURITY DEFINER"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("statements:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if other := viewsOfAnotherDefiner(views, "new_user"); len(other) != 1 || !strings.HasPrefix(other[0], "customer_mv") {
		t.Errorf("views of another definer: %v, want customer_mv only", other)
	}
	if got := viewSecuritySQL(views, "old_user"); len(got) != 1 || !strings.Contains(got[0], stepsView) {
		t.Errorf("with old_user as the current user only %s moves: %v", stepsView, got)
	}
	if storedDefiner("CREATE MATERIALIZED VIEW x AS SELECT 1") != "" {
		t.Error("a view without the clause has no definer")
	}
}

// 3.4: the user, the password from the Secret (set again at every start) and the two grants, and nothing else.
func TestCollectorUserSQL(t *testing.T) {
	got := collectorUserSQL("otel", "pa'ss\\word")
	want := []string{
		"CREATE USER IF NOT EXISTS ambit_collector IDENTIFIED WITH sha256_password BY 'pa\\'ss\\\\word'",
		"ALTER USER ambit_collector IDENTIFIED WITH sha256_password BY 'pa\\'ss\\\\word'",
		"GRANT CREATE DATABASE ON `otel`.* TO ambit_collector",
		"GRANT CREATE TABLE, INSERT ON `otel`.`otel_logs` TO ambit_collector",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("statements:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, s := range got {
		if strings.Contains(strings.ToUpper(s), "SELECT") || strings.Contains(s, "ALL") || strings.Contains(s, "WITH GRANT OPTION") {
			t.Errorf("the collector's user must get no more than CREATE DATABASE, CREATE TABLE and INSERT: %s", s)
		}
	}
}

// 2.4: the token is 40 random characters, made once; a second call and a second replica read the same one.
func TestCollectorTokenIsMadeOnce(t *testing.T) {
	kube := fake.NewClientset()
	if err := EnsureCollectorToken(t.Context(), kube, ns); err != nil {
		t.Fatal(err)
	}
	s1, err := kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorTokenSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(s1.Data["token"]); n != 40 {
		t.Fatalf("token has %d characters, want 40", n)
	}
	if err := EnsureCollectorToken(t.Context(), kube, ns); err != nil {
		t.Fatal(err)
	}
	s2, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorTokenSecret, metav1.GetOptions{})
	if string(s1.Data["token"]) != string(s2.Data["token"]) {
		t.Error("the second start made a new token")
	}
}

// A Secret that exists without a token (someone emptied it) is an error, never an empty token that the collector would accept.
func TestCollectorTokenSecretWithoutTokenIsAnError(t *testing.T) {
	kube := fake.NewClientset()
	if _, err := kube.CoreV1().Secrets(ns).Create(t.Context(), secretWith(CollectorTokenSecret, map[string]string{"token": ""}), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCollectorToken(t.Context(), kube, ns); err == nil {
		t.Error("an empty token was accepted")
	}
}

// 3.4: the password is written first (all replicas agree on it before any SQL runs); "ready" only after the SQL step succeeded.
func TestCollectorAccessWritesPasswordFirstAndReadyLast(t *testing.T) {
	kube := fake.NewClientset()
	var seenPassword string
	var readyBeforeStep bool
	step := func(ctx context.Context, password string) error {
		seenPassword = password
		s, err := kube.CoreV1().Secrets(ns).Get(ctx, CollectorClickHouseSecret, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("the Secret does not exist when the SQL step runs: %v", err)
		}
		_, readyBeforeStep = s.Data["ready"]
		if string(s.Data["password"]) != password {
			t.Errorf("the step got a password that is not the Secret's")
		}
		return nil
	}
	if err := EnsureCollectorAccess(t.Context(), kube, ns, step); err != nil {
		t.Fatal(err)
	}
	if readyBeforeStep {
		t.Error("ready was there before the SQL step ran")
	}
	s, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorClickHouseSecret, metav1.GetOptions{})
	if len(s.Data["ready"]) == 0 || string(s.Data["password"]) != seenPassword || len(seenPassword) != 40 {
		t.Errorf("after success the Secret has ready=%q and password of %d characters", s.Data["ready"], len(s.Data["password"]))
	}
}

func TestCollectorAccessNeverWritesReadyWhenTheStepFails(t *testing.T) {
	kube := fake.NewClientset()
	err := EnsureCollectorAccess(t.Context(), kube, ns, func(context.Context, string) error { return errors.New("clickhouse is down") })
	if err == nil {
		t.Fatal("the failure was swallowed")
	}
	s, gerr := kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorClickHouseSecret, metav1.GetOptions{})
	if gerr != nil {
		t.Fatalf("the password Secret must exist even when the SQL fails (the next try uses it): %v", gerr)
	}
	if _, ok := s.Data["ready"]; ok {
		t.Error("ready was written although the SQL step failed")
	}
	// the next try with a working step opens the gate and keeps the password
	pw := string(s.Data["password"])
	if err := EnsureCollectorAccess(t.Context(), kube, ns, func(context.Context, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	s, _ = kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorClickHouseSecret, metav1.GetOptions{})
	if len(s.Data["ready"]) == 0 || string(s.Data["password"]) != pw {
		t.Errorf("after the second try: ready=%q, password kept=%v", s.Data["ready"], string(s.Data["password"]) == pw)
	}
}

// The password changes while the SQL step runs (the Secret was deleted and made again): ready is not written for the old password.
func TestCollectorAccessNoReadyWhenThePasswordChangedDuringTheStep(t *testing.T) {
	kube := fake.NewClientset()
	err := EnsureCollectorAccess(t.Context(), kube, ns, func(ctx context.Context, _ string) error {
		sec, err := kube.CoreV1().Secrets(ns).Get(ctx, CollectorClickHouseSecret, metav1.GetOptions{})
		if err != nil {
			return err
		}
		sec.Data["password"] = []byte("another-password")
		_, err = kube.CoreV1().Secrets(ns).Update(ctx, sec, metav1.UpdateOptions{})
		return err
	})
	if err == nil {
		t.Fatal("ready was written for a password that was never set in ClickHouse")
	}
	s, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorClickHouseSecret, metav1.GetOptions{})
	if _, ok := s.Data["ready"]; ok {
		t.Error("ready is in the Secret")
	}
	// the next try sets the new password and opens the gate
	var seen string
	if err := EnsureCollectorAccess(t.Context(), kube, ns, func(_ context.Context, pw string) error { seen = pw; return nil }); err != nil {
		t.Fatal(err)
	}
	s, _ = kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorClickHouseSecret, metav1.GetOptions{})
	if seen != "another-password" || len(s.Data["ready"]) == 0 {
		t.Errorf("second try: step saw %q, ready=%q", seen, s.Data["ready"])
	}
}

// Two replicas that start together agree on one password, and the SQL step of each uses that password.
func TestCollectorAccessTwoReplicasAgreeOnOnePassword(t *testing.T) {
	kube := fake.NewClientset()
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := EnsureCollectorAccess(t.Context(), kube, ns, func(_ context.Context, pw string) error {
				mu.Lock()
				seen[pw] = true
				mu.Unlock()
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	s, _ := kube.CoreV1().Secrets(ns).Get(t.Context(), CollectorClickHouseSecret, metav1.GetOptions{})
	if len(seen) != 1 || !seen[string(s.Data["password"])] {
		t.Errorf("the replicas used %d different passwords, and the Secret has another or none", len(seen))
	}
}

// Two replicas that start together end with one token: the one that loses the race to create the Secret reads the winner's.
func TestCollectorTokenTwoReplicasAgreeOnOneToken(t *testing.T) {
	for range 20 { // the race is short; a few rounds make it likely that both create at once
		kube := fake.NewClientset()
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := EnsureCollectorToken(t.Context(), kube, ns); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		list, _ := kube.CoreV1().Secrets(ns).List(t.Context(), metav1.ListOptions{})
		if len(list.Items) != 1 || len(list.Items[0].Data["token"]) != 40 {
			t.Fatalf("%d Secrets after two starts, want one with a token of 40 characters", len(list.Items))
		}
	}
}

func secretWith(name string, data map[string]string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, Data: map[string][]byte{}}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}
