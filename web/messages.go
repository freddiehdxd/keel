package web

import (
	"encoding/json"
	"strings"
	"unicode/utf16"
)

// MessageKind is the meaning of a message shown to the visitor.
type MessageKind string

// Message kinds. They match the kinds of ui.Alert.
const (
	// KindNotice is neutral information.
	KindNotice MessageKind = "notice"
	// KindSuccess says something worked.
	KindSuccess MessageKind = "success"
	// KindWarning says something needs attention.
	KindWarning MessageKind = "warning"
	// KindError says something went wrong.
	KindError MessageKind = "error"
)

// valid reports whether k is one of the four kinds.
func (k MessageKind) valid() bool {
	return k == KindNotice || k == KindSuccess || k == KindWarning || k == KindError
}

// Message is one short message for the visitor: a toast, or a one-time
// message shown on the next page.
type Message struct {
	// Kind is the meaning of the message.
	Kind MessageKind `json:"k"`
	// Text is the message. It is plain text and is always escaped when
	// shown.
	Text string `json:"t"`
}

// ToastEvent is the browser event that shows toasts. Keel's script listens
// for it; the server raises it through the HX-Trigger response header with
// the detail {"messages":[{"k":"error","t":"…"}]}.
const ToastEvent = "keel:toast"

// toastHeader returns the HX-Trigger header value that raises ToastEvent with
// msgs, keeping any events already in existing, which may be a JSON object or
// a comma-separated list of event names.
func toastHeader(existing string, msgs []Message) string {
	events := map[string]json.RawMessage{}
	existing = strings.TrimSpace(existing)
	switch {
	case existing == "":
	case strings.HasPrefix(existing, "{"):
		if err := json.Unmarshal([]byte(existing), &events); err != nil {
			events = map[string]json.RawMessage{}
		}
	default:
		for _, name := range strings.Split(existing, ",") {
			if name = strings.TrimSpace(name); name != "" {
				events[name] = json.RawMessage("{}")
			}
		}
	}
	var detail struct {
		Messages []Message `json:"messages"`
	}
	if raw, ok := events[ToastEvent]; ok {
		_ = json.Unmarshal(raw, &detail)
	}
	detail.Messages = append(detail.Messages, msgs...)
	raw, _ := json.Marshal(detail)
	events[ToastEvent] = raw
	out, _ := json.Marshal(events)
	return asciiJSON(out)
}

// asciiJSON rewrites JSON so that it holds only printable ASCII, which is all
// an HTTP header value may carry. Characters outside ASCII can only occur
// inside strings, where a \uXXXX escape means the same thing.
func asciiJSON(data []byte) string {
	var b strings.Builder
	const hex = "0123456789abcdef"
	escape := func(u uint16) {
		b.WriteString(`\u`)
		b.WriteByte(hex[u>>12])
		b.WriteByte(hex[u>>8&0xf])
		b.WriteByte(hex[u>>4&0xf])
		b.WriteByte(hex[u&0xf])
	}
	for _, r := range string(data) {
		switch {
		case r >= 0x20 && r < 0x7f:
			b.WriteRune(r)
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			escape(uint16(hi))
			escape(uint16(lo))
		default:
			escape(uint16(r))
		}
	}
	return b.String()
}
