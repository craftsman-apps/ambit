package otlplog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc/metadata"
)

// Deliver sends one record now and says whether the collector took it. It does not queue, retry or count: it is for a
// caller that keeps the record until it is delivered.
func (e *Exporter) Deliver(ctx context.Context, rec *logspb.LogRecord) error {
	if e.token != "" {
		b, err := os.ReadFile(e.token)
		if err != nil {
			return err
		}
		t := strings.TrimSpace(string(b))
		if t == "" {
			return errors.New("the collector token file is empty")
		}
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+t)
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	e.conn.ResetConnectBackoff() // the collector has just come back: dial now
	resp, err := e.logs.Export(ctx, &collogs.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{
		Resource:  &resourcepb.Resource{Attributes: []*commonpb.KeyValue{Str("service.name", e.service)}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{rec}}},
	}}})
	if err != nil {
		return err
	}
	if n := resp.GetPartialSuccess().GetRejectedLogRecords(); n > 0 {
		return fmt.Errorf("the collector rejected the record: %s", resp.GetPartialSuccess().GetErrorMessage())
	}
	return nil
}
