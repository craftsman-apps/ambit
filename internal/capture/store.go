package capture

import (
	"context"
	"time"
)

// Row is one stored line of ambit_capture_v1: one text (a prompt message, an answer, ...) of one call for one window, sealed; or a
// line without content that says why there is none (Note), or a reference to a prompt message stored before (Note "reference").
type Row struct {
	TS          time.Time
	Window      string
	SubjectHash string // 16 bytes, hex-encoded (32 characters)
	StepID      string // span ID
	CallID      string
	Part        string
	Seq         uint16 // the place of a prompt message in its prompt
	MsgHash     string // 16 bytes, hex: the masked message, for new-messages-only storage
	Sealed      []byte
	PlainBytes  uint32
	Cut         bool
	Masked      uint16 // places masked
	Note        string // "", "reference", "masking failed", "no key"
	ExpiresAt   time.Time
}

// Notes of a row without content.
const (
	NoteReference     = "reference"
	NoteMaskingFailed = "masking failed"
	NoteNoKey         = "no key"
)

// Sink writes rows. It is insert-only: ambit-capture has no way to read what it wrote.
type Sink interface {
	Insert(ctx context.Context, rows []Row) error
}
