package capture

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ClickHouse writes rows over the HTTP interface in RowBinary. It sends an INSERT and nothing else: the receiver's user has no
// other right, and the driver's batch API reads the table's columns first, which needs SELECT.
type ClickHouse struct {
	Addr     string // host:port of the HTTP or HTTPS interface
	User     string
	Password string
	Database string
	TLS      *tls.Config // nil: plain HTTP
	Client   *http.Client
}

func (c *ClickHouse) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: c.TLS}}
}

// Insert writes the rows in one request. It returns an error when ClickHouse does not take them; the caller counts the loss.
func (c *ClickHouse) Insert(ctx context.Context, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	body, err := EncodeRows(rows)
	if err != nil {
		return err
	}
	scheme := "http"
	if c.TLS != nil {
		scheme = "https"
	}
	q := url.Values{"query": {"INSERT INTO " + CaptureTable + " (" + strings.Join(CaptureColumns, ", ") + ") FORMAT RowBinary"}, "database": {c.Database}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, scheme+"://"+c.Addr+"/?"+q.Encode(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.User, c.Password)
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("ClickHouse answered %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// EncodeRows writes rows as ClickHouse RowBinary, in the order of CaptureColumns.
func EncodeRows(rows []Row) ([]byte, error) {
	var b []byte
	str := func(s string) { b = binary.AppendUvarint(b, uint64(len(s))); b = append(b, s...) }
	fixed16 := func(h string) error {
		raw := make([]byte, 16)
		if h != "" {
			d, err := hex.DecodeString(h)
			if err != nil || len(d) != 16 {
				return fmt.Errorf("a hash must be 16 bytes of hex: %q", h)
			}
			raw = d
		}
		b = append(b, raw...)
		return nil
	}
	for _, r := range rows {
		b = binary.LittleEndian.AppendUint64(b, uint64(r.TS.UnixNano())) // DateTime64(9): nanoseconds since the epoch
		str(r.Window)
		if err := fixed16(r.SubjectHash); err != nil {
			return nil, err
		}
		str(r.StepID)
		str(r.CallID)
		str(r.Part)
		b = binary.LittleEndian.AppendUint16(b, r.Seq)
		if err := fixed16(r.MsgHash); err != nil {
			return nil, err
		}
		str(r.Note)
		b = binary.AppendUvarint(b, uint64(len(r.Sealed)))
		b = append(b, r.Sealed...)
		b = binary.LittleEndian.AppendUint32(b, r.PlainBytes)
		b = append(b, byte(btoi(r.Cut)))
		b = binary.LittleEndian.AppendUint16(b, r.Masked)
		b = binary.LittleEndian.AppendUint32(b, uint32(r.ExpiresAt.Unix()))
	}
	return b, nil
}
