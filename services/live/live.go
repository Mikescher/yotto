// Package live fans out server events (job changes, later others) to the SSE clients of /api/events.
package live

import (
	"encoding/json"
	"sync"

	"github.com/rs/zerolog/log"
)

// Message is one SSE event: Kind becomes the event name, Data its JSON payload.
type Message struct {
	Kind string
	Data json.RawMessage
}

// KindResync tells a client that it missed messages and has to reload what it shows.
const KindResync = "resync"

const subscriberBuffer = 256

type Broker struct {
	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

func New() *Broker {
	return &Broker{subs: map[*Subscription]struct{}{}}
}

type Subscription struct {
	C      chan Message
	b      *Broker
	missed bool
}

func (b *Broker) Subscribe() *Subscription {
	s := &Subscription{C: make(chan Message, subscriberBuffer), b: b}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	return s
}

func (s *Subscription) Close() {
	s.b.mu.Lock()
	delete(s.b.subs, s)
	s.b.mu.Unlock()
}

// Publish never blocks: a subscriber whose buffer is full drops the message and gets a resync once there is room.
func (b *Broker) Publish(kind string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		log.Error().Err(err).Str("kind", kind).Msg("Failed to marshal live message")
		return
	}
	msg := Message{Kind: kind, Data: raw}

	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs {
		if s.missed {
			select {
			case s.C <- Message{Kind: KindResync, Data: json.RawMessage("{}")}:
				s.missed = false
			default:
				continue
			}
		}
		select {
		case s.C <- msg:
		default:
			s.missed = true
		}
	}
}

func (b *Broker) SubscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

// Encode builds a message without publishing it (e.g. the initial state of a new stream).
func Encode(kind string, data any) (Message, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Message{}, err
	}
	return Message{Kind: kind, Data: raw}, nil
}
