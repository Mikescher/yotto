// Package scntest has an in-memory SimpleCloudNotifier for tests; pass (*Fake).Send as connections.Config.SCNSender.
package scntest

import (
	"context"
	"strings"
	"sync"

	"yotto/services/connections"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
	"git.blackforestbytes.com/BlackForestBytes/goext/scn"
)

// Fake answers like the SCN server via goext/scn: a wrong key fails with scn.ErrAuthFailed, a repeated message id
// is accepted but suppressed.
type Fake struct {
	key string

	mu       sync.Mutex
	messages []connections.SCNMessage
	seen     map[string]bool
	fail     int
	requests int
}

// New accepts only send key key.
func New(key string) *Fake {
	return &Fake{key: key, seen: map[string]bool{}}
}

func (f *Fake) Send(ctx context.Context, key string, m connections.SCNMessage) (scn.MessageResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if key != f.key {
		return scn.MessageResponse{}, exerr.New(scn.ErrAuthFailed, "Failed to authenticate user").Build()
	}
	if f.fail > 0 {
		f.fail--
		return scn.MessageResponse{}, exerr.New(scn.ErrOther, "503 Service Unavailable").Build()
	}
	suppress := m.MessageID != "" && f.seen[m.MessageID]
	if !suppress {
		f.seen[m.MessageID] = true
		f.messages = append(f.messages, m)
	}
	return scn.MessageResponse{Success: true, SuppressSend: suppress, SCNMessageID: "M"}, nil
}

// FailNext answers the next n sends with a server error.
func (f *Fake) FailNext(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = n
}

// Requests counts all sends, failed ones included.
func (f *Fake) Requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// Messages are the delivered (not suppressed) messages.
func (f *Fake) Messages() []connections.SCNMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]connections.SCNMessage(nil), f.messages...)
}

// Titles of the delivered messages starting with prefix.
func (f *Fake) Titles(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var res []string
	for _, m := range f.messages {
		if strings.HasPrefix(m.Title, prefix) {
			res = append(res, m.Title)
		}
	}
	return res
}
