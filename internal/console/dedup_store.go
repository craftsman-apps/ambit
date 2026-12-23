package console

// Deduplication of audit records that arrive twice (#1136).
//
// ClickHouse writes a record at least once: a sender that got no answer sends its block again, and the collector sends a
// batch again after a ClickHouse restart. non_replicated_deduplication_window keeps the hashes of the last blocks of a
// MergeTree table and drops an identical block; it is 0 (off) by default. The console sets it to 1000 on otel_logs and on
// the five summary tables that the views fill: a dropped block then also does not change the summaries, because
// deduplicate_blocks_in_dependent_materialized_views is on by default since 26.2 (checked on 26.3.80.13: synchronous and
// asynchronous inserts are both deduplicated). The collector sends synchronous inserts (async_insert=0), so a repeat is
// a block of its own; on 26.3 a repeat and a new block in one asynchronous flush of a partitioned table can lose the new
// block. The console waits for the collector rollout with the synchronous configuration before it sets the window.
//
// A table with a Replicated... or Shared... engine has its own deduplication window (and may refuse this setting): it is
// left alone. The value is read before it is changed, and a table that is already set is not altered again. A console
// that may not change a table starts anyway and logs one warning.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"
)

// ClickHouse 26.3 stores two hashes for each block, so 1000 hashes are about 500 blocks.
const dedupWindow = 1000

// dedupRolloutMargin is added to the collector pod's termination grace period before the deduplication window is set.
const dedupRolloutMargin = 5 * time.Second

// dedupGateWaitLogAfter is how long the console waits for the collector before it logs one warning that it is still waiting.
var dedupGateWaitLogAfter = 5 * time.Minute

// dedupTables are otel_logs and the five tables that its materialized views fill.
func dedupTables() []string {
	return []string{logsTable, callsTable, stepsTable, llmTable, compressTable, classifierTable}
}

var dedupWindowRE = regexp.MustCompile(`\bnon_replicated_deduplication_window\s*=\s*([0-9]+)\b`)

// dedupWindowIn reads non_replicated_deduplication_window from the table's engine_full (ClickHouse writes an explicit
// setting there; an absent setting is 0). ok is false when the setting is absent.
func dedupWindowIn(engineFull string) (n int, ok bool) {
	m := dedupWindowRE.FindStringSubmatch(engineFull)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

// ownDedupEngine says whether the table has its own deduplication window: ReplicatedMergeTree and SharedMergeTree
// families are left alone.
func ownDedupEngine(engine string) bool {
	return strings.HasPrefix(engine, "Replicated") || strings.HasPrefix(engine, "Shared")
}

// dedupNoAlter says whether err is ClickHouse refusing the ALTER because the console user may not change the table
// (ACCESS_DENIED, code 497). That right is not retried; any other error can be temporary and is retried by the caller.
func dedupNoAlter(err error) bool {
	var ex *clickhouse.Exception
	if errors.As(err, &ex) && ex.Code == 497 {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "code: 497") || strings.Contains(s, "Not enough privileges") || strings.Contains(s, "ACCESS_DENIED")
}

// ensureDedupWindows sets non_replicated_deduplication_window on otel_logs and the five summary tables when they are not
// Replicated or Shared and do not have the window yet. A missing ALTER right is logged once and left alone; a temporary
// error is returned so the caller can try again.
func ensureDedupWindows(ctx context.Context, db execer) error {
	q, ok := db.(queryer)
	if !ok { // the fake database of a unit test: nothing to alter
		return nil
	}
	var denied, failed []string
	var deniedErr, firstErr error
	for _, table := range dedupTables() {
		var engine, engineFull string
		err := q.QueryRowContext(ctx, `SELECT engine, engine_full FROM system.tables WHERE database = currentDatabase() AND name = '`+table+`'`).Scan(&engine, &engineFull)
		if errors.Is(err, sql.ErrNoRows) {
			continue // not created (yet)
		}
		if err != nil {
			if dedupNoAlter(err) {
				denied = append(denied, table)
				if deniedErr == nil {
					deniedErr = err
				}
				continue
			}
			failed = append(failed, table)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ownDedupEngine(engine) {
			continue
		}
		if n, ok := dedupWindowIn(engineFull); ok && n >= dedupWindow {
			continue
		}
		stmt := "ALTER TABLE " + table + " MODIFY SETTING non_replicated_deduplication_window = " + strconv.Itoa(dedupWindow)
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			if dedupNoAlter(err) {
				denied = append(denied, table)
				if deniedErr == nil {
					deniedErr = err
				}
				continue
			}
			failed = append(failed, table)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	// Name a table refused with 497 even when another table failed: the refused table needs a right that no retry gives.
	if len(denied) > 0 {
		slog.Warn("audit duplicates: cannot set non_replicated_deduplication_window = "+strconv.Itoa(dedupWindow)+" on every table; a record written twice stays twice in those tables (the ClickHouse user needs ALTER on them)",
			"tables", denied, "err", deniedErr)
	}
	if len(failed) > 0 {
		return fmt.Errorf("set non_replicated_deduplication_window = %d: %w", dedupWindow, firstErr)
	}
	return nil
}

// CollectorReadyForDedup says whether the audit collector Deployment has finished its rollout and its mounted
// configuration tells the ClickHouse exporter to send synchronous inserts (async_insert=0). The console reads the
// Deployment and its ConfigMap, both already in its Role; it reads no pod.
func CollectorReadyForDedup(ctx context.Context, kube kubernetes.Interface, ns string) (bool, error) {
	d, err := kube.AppsV1().Deployments(ns).Get(ctx, "ambit-otel-collector", metav1.GetOptions{})
	if err != nil {
		return false, fmt.Errorf("get deployment ambit-otel-collector: %w", err)
	}
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	if d.Status.ObservedGeneration < d.Generation || d.Status.UpdatedReplicas != desired || d.Status.ReadyReplicas != desired ||
		d.Status.AvailableReplicas != desired || d.Status.UnavailableReplicas != 0 || d.Status.Replicas != desired {
		return false, nil // the old collector pods may still run
	}
	// status.replicas does not count pods that are terminating. Wait until a pod of the previous rollout has finished its
	// termination grace period (and a small margin) after the Deployment's Progressing condition says the rollout is done.
	// The condition time stays the same across a console restart, so the wait does not start again.
	progressingAt := time.Time{}
	for _, c := range d.Status.Conditions {
		if c.Type == "Progressing" && c.Status == "True" && c.Reason == "NewReplicaSetAvailable" {
			progressingAt = c.LastUpdateTime.Time
			if progressingAt.IsZero() {
				progressingAt = c.LastTransitionTime.Time
			}
			break
		}
	}
	if progressingAt.IsZero() {
		return false, nil
	}
	grace := int64(30)
	if d.Spec.Template.Spec.TerminationGracePeriodSeconds != nil {
		grace = *d.Spec.Template.Spec.TerminationGracePeriodSeconds
	}
	if grace < 0 {
		grace = 0
	}
	if time.Since(progressingAt) < time.Duration(grace)*time.Second+dedupRolloutMargin {
		return false, nil
	}
	var cmName string
	for _, v := range d.Spec.Template.Spec.Volumes {
		if v.Name == "config" && v.ConfigMap != nil {
			cmName = v.ConfigMap.Name
			break
		}
	}
	if cmName == "" {
		return false, fmt.Errorf("deployment ambit-otel-collector has no config volume")
	}
	cm, err := kube.CoreV1().ConfigMaps(ns).Get(ctx, cmName, metav1.GetOptions{})
	if err != nil {
		return false, fmt.Errorf("get configmap %s: %w", cmName, err)
	}
	var cfg struct {
		Exporters struct {
			Clickhouse struct {
				ConnectionParams map[string]string `json:"connection_params"`
				AsyncInsert      *bool             `json:"async_insert"`
			} `json:"clickhouse"`
		} `json:"exporters"`
	}
	if err := yaml.Unmarshal([]byte(cm.Data["config.yaml"]), &cfg); err != nil {
		return false, fmt.Errorf("parse configmap %s config.yaml: %w", cmName, err)
	}
	ex := cfg.Exporters.Clickhouse
	if v, ok := ex.ConnectionParams["async_insert"]; ok {
		v = strings.ToLower(strings.TrimSpace(v))
		return v == "0" || v == "false", nil
	}
	return ex.AsyncInsert != nil && !*ex.AsyncInsert, nil
}
