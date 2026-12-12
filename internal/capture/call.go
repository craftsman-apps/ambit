package capture

import (
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
)

// Part names, as stored in ambit_capture_v1.part.
const (
	PartPrompt    = "prompt-message"
	PartAnswer    = "answer"
	PartToolCalls = "tool-calls"
	PartArguments = "arguments"
	PartResult    = "result"
)

// Field is one content attribute of a span: the text the gateway sent (JSON, cut by the gateway) and the full size it had.
type Field struct {
	Part string
	Text string
	Size int64 // the uncut size in bytes; 0 when the gateway sent none
}

// Cut reports whether the gateway cut the text.
func (f Field) Cut() bool { return f.Size > int64(len(f.Text)) }

// Call is what ambit-capture reads from one span.
type Call struct {
	SpanID, CallID string
	Start          time.Time
	Email          string
	Groups         []string
	Agent          string
	Server, Model  string
	Window         string // the first window the gateway matched (the receiver matches all of them itself)
	Fields         []Field
}

// Subject is the caller whose content this is: the email, else the agent, else "". Calls without an identity belong to no person.
func (c Call) Subject() string {
	switch {
	case c.Email != "":
		return strings.ToLower(c.Email)
	case c.Agent != "":
		return "agent:" + c.Agent
	}
	return "unknown"
}

var contentAttrs = []struct{ Attr, Part string }{
	{AttrPrompt, PartPrompt}, {AttrCompletion, PartAnswer}, {AttrToolCalls, PartToolCalls},
	{AttrToolArguments, PartArguments}, {AttrToolResult, PartResult},
}

// FromSpan reads the span's attributes. A span without a span ID or a start time is not a call (the checks drop it).
func FromSpan(s *tracev1.Span) Call {
	at := map[string]*commonv1.AnyValue{}
	for _, kv := range s.GetAttributes() {
		at[kv.GetKey()] = kv.GetValue()
	}
	str := func(k string) string { return anyString(at[k]) }
	c := Call{SpanID: hex.EncodeToString(s.GetSpanId()), CallID: validID(str(AttrCallID)), Email: str(AttrEmail), Agent: str(AttrAgent),
		Server: str(AttrServer), Model: str(AttrModel), Window: str(WindowAttr), Groups: anyStrings(at[AttrGroups])}
	if n := s.GetStartTimeUnixNano(); n != 0 {
		c.Start = time.Unix(0, int64(n)).UTC()
	}
	for _, a := range contentAttrs {
		text := str(a.Attr)
		if text == "" || text == `""` || text == "null" || text == "[]" {
			continue
		}
		size, _ := strconv.ParseInt(str(a.Attr+SizeSuffix), 10, 64)
		if v := at[a.Attr+SizeSuffix]; v != nil && v.GetIntValue() != 0 {
			size = v.GetIntValue()
		}
		c.Fields = append(c.Fields, Field{Part: a.Part, Text: text, Size: size})
	}
	return c
}

func anyString(v *commonv1.AnyValue) string {
	if v == nil {
		return ""
	}
	switch x := v.GetValue().(type) {
	case *commonv1.AnyValue_StringValue:
		return x.StringValue
	case *commonv1.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	}
	return ""
}

var idChars = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// validID keeps the call ID the gateway made (letters, digits and . _ : -). The ID goes into rows without content, so it is never free text.
func validID(s string) string {
	if idChars.MatchString(s) {
		return s
	}
	return ""
}

// anyStrings reads a list of strings written as an array or as a JSON array text. Any other text is one value: a group name may hold a comma.
func anyStrings(v *commonv1.AnyValue) []string {
	if v == nil {
		return nil
	}
	if a := v.GetArrayValue(); a != nil {
		var out []string
		for _, e := range a.GetValues() {
			if s := anyString(e); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	s := strings.TrimSpace(anyString(v))
	if s == "" {
		return nil
	}
	var list []string
	if strings.HasPrefix(s, "[") && json.Unmarshal([]byte(s), &list) == nil {
		return list
	}
	return []string{s}
}
