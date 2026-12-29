package mail

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Captured is a message held by Capture.
type Captured struct {
	// ID identifies the message in the capture folder.
	ID string `json:"id"`
	// At is when the message was "sent".
	At time.Time `json:"at"`
	// From, To, Subject, Text and HTML are the message as it would have gone
	// out.
	From    string `json:"from"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	HTML    string `json:"html,omitempty"`
}

// Capture is the development Sender: it sends nothing and writes each
// message to a folder as a small JSON file, so that messages survive the
// server restarts live reload causes. The dev-only page /dev/mail shows them.
type Capture struct {
	dir  string
	from string
	keep int
	mu   sync.Mutex
}

// captureID is the only shape a message ID may have, which is what stops an
// ID from naming a file outside the folder.
var captureID = regexp.MustCompile(`^[0-9]{10,20}-[0-9a-f]{8}$`)

// NewCapture returns a Capture that stores messages in dir, creating it if
// needed. from is the sender shown on captured messages. Only the newest 200
// messages are kept.
func NewCapture(dir, from string) (*Capture, error) {
	if err := checkFrom(from); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Capture{dir: dir, from: from, keep: 200}, nil
}

// Send stores m. It applies the same checks a real sender does, so a message
// that would be refused in production is refused in development too.
func (c *Capture) Send(_ context.Context, m Message) error {
	if err := Validate(c.from, m); err != nil {
		return err
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	now := time.Now()
	msg := Captured{
		ID:      fmt.Sprintf("%d-%s", now.UnixNano(), hex.EncodeToString(b[:])),
		At:      now,
		From:    c.from,
		To:      m.To,
		Subject: m.Subject,
		Text:    m.Text,
		HTML:    m.HTML,
	}
	data, err := json.MarshalIndent(msg, "", "  ")
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.WriteFile(filepath.Join(c.dir, msg.ID+".json"), data, 0o600); err != nil {
		return err
	}
	c.prune()
	return nil
}

// ids returns the stored message IDs, newest first.
func (c *Capture) ids() ([]string, error) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if ok && !e.IsDir() && captureID.MatchString(id) {
			ids = append(ids, id)
		}
	}
	// IDs start with the time in nanoseconds, so sorting by length then text
	// is sorting by time.
	sort.Slice(ids, func(i, j int) bool {
		if len(ids[i]) != len(ids[j]) {
			return len(ids[i]) > len(ids[j])
		}
		return ids[i] > ids[j]
	})
	return ids, nil
}

// prune deletes all but the newest messages. The caller holds the lock.
func (c *Capture) prune() {
	ids, err := c.ids()
	if err != nil || len(ids) <= c.keep {
		return
	}
	for _, id := range ids[c.keep:] {
		_ = os.Remove(filepath.Join(c.dir, id+".json"))
	}
}

// List returns the captured messages, newest first.
func (c *Capture) List() ([]Captured, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids, err := c.ids()
	if err != nil {
		return nil, err
	}
	out := make([]Captured, 0, len(ids))
	for _, id := range ids {
		if msg, err := c.read(id); err == nil {
			out = append(out, msg)
		}
	}
	return out, nil
}

// Get returns one captured message. An ID that is not exactly the shape
// Capture generates is refused, so it cannot name another file.
func (c *Capture) Get(id string) (Captured, error) {
	if !captureID.MatchString(id) {
		return Captured{}, errors.New("no such message")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.read(id)
}

// read loads one message file. The caller has validated id and holds the
// lock.
func (c *Capture) read(id string) (Captured, error) {
	data, err := os.ReadFile(filepath.Join(c.dir, id+".json"))
	if err != nil {
		return Captured{}, errors.New("no such message")
	}
	var msg Captured
	if err := json.Unmarshal(data, &msg); err != nil {
		return Captured{}, errors.New("no such message")
	}
	msg.ID = id
	return msg, nil
}
