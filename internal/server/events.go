package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/erlidev/eika/internal/event"
	"github.com/erlidev/eika/internal/store"
)

// Bounds on one event stream connection.
const (
	// writeTimeout bounds one event write, so that a client that stops
	// reading its socket cannot hold a goroutine forever.
	writeTimeout = 10 * time.Second
	// maxClientMessage bounds a request from the client. Requests are a
	// topic list or a replay ask; neither is large.
	maxClientMessage = 64 * 1024
	// maxReplayTopics bounds how many topics one client subscribes to.
	maxReplayTopics = 64
)

// The request types a client sends on the event stream.
const (
	requestSubscribe = "subscribe"
	requestReplay    = "session.replay"
)

// streamRequest is a message from a client on the event stream. Type decides
// which of the other fields carry meaning.
type streamRequest struct {
	Type string `json:"type"`
	// Topics replaces the subscription's topics on a subscribe request.
	Topics []string `json:"topics,omitempty"`
	// SessionID is the session to replay on a session.replay request.
	SessionID string `json:"session_id,omitempty"`
	// Since replays only the entries after this one. Empty replays the whole
	// path from the session's root.
	Since string `json:"since,omitempty"`
}

// handleEvents serves the event stream: one WebSocket per client, subscribed
// to the topics it asks for, with replay of the messages it missed.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	// A same-origin handshake is always accepted; anything else has to be an
	// origin the deployment named, so that a page on another site cannot open
	// the stream with a token it tricked the browser into sending.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: s.cfg.AllowedOrigins,
	})
	if err != nil {
		s.log.Warn("accept event stream", "error", err)
		return
	}
	conn.SetReadLimit(maxClientMessage)

	ctx, cancel := context.WithCancel(r.Context())
	sub := s.deps.Bus.Subscribe(topicsOf(r.URL.Query().Get("topics"))...)
	// Closing the connection ends the reader's read, so the handler can wait
	// for the reader before dropping the subscription it changes.
	var reader sync.WaitGroup
	defer func() {
		cancel()
		_ = conn.CloseNow()
		reader.Wait()
		sub.Close()
	}()

	if since := r.URL.Query().Get("since"); since != "" {
		if err := s.replayFrom(ctx, conn, since); err != nil {
			s.closeWith(conn, err)
			return
		}
	}

	// The reader owns the connection's requests and the writer owns its
	// events; whichever stops first cancels the other.
	reader.Go(func() {
		defer cancel()
		s.readRequests(ctx, conn, sub)
	})
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-sub.Events():
			if !ok {
				return
			}
			data, err := s.encoded.encode(e)
			if err != nil {
				s.log.Error("encode event for the stream", "type", e.Type, "error", err)
				continue
			}
			if err := writeFrame(ctx, conn, data); err != nil {
				return
			}
		}
	}
}

// readRequests handles the messages a client sends until it disconnects.
func (s *Server) readRequests(ctx context.Context, conn *websocket.Conn, sub *event.Subscription) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var req streamRequest
		if err := json.Unmarshal(data, &req); err != nil {
			s.closeWith(conn, invalidf("decode stream request: %v", err))
			return
		}
		switch req.Type {
		case requestSubscribe:
			if len(req.Topics) > maxReplayTopics {
				s.closeWith(conn, invalidf("at most %d topics may be subscribed", maxReplayTopics))
				return
			}
			sub.Subscribe(req.Topics...)
		case requestReplay:
			if err := s.replaySession(ctx, conn, req.SessionID, req.Since); err != nil {
				s.closeWith(conn, err)
				return
			}
		default:
			s.closeWith(conn, invalidf("unknown request type %q", req.Type))
			return
		}
	}
}

// writeFrame sends one encoded event to the client.
func writeFrame(ctx context.Context, conn *websocket.Conn, data []byte) error {
	writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return conn.Write(writeCtx, websocket.MessageText, data)
}

// encodedEvents shares one encoding of an event among the connections it goes
// to. Every subscriber of a topic is handed the same event, so the first
// connection to write it encodes it and the others find the bytes here. It
// keeps only the last few events: connections write an event within moments
// of each other, and the cache must not keep a stream's history alive.
type encodedEvents struct {
	mu     sync.Mutex
	recent [encodedEventsKept]encodedEvent
	next   int
}

// encodedEventsKept is how many recent events encodedEvents remembers.
const encodedEventsKept = 8

type encodedEvent struct {
	event event.Event
	data  []byte
}

// encode returns the JSON of e, from the cache when an identical event was
// encoded a moment ago. Two events are identical when they share their type,
// topic, time and payload bytes: the payload is the same array, which the
// cached copy keeps alive, so it cannot have been reused for another event.
func (c *encodedEvents) encode(e event.Event) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.recent {
		if r.data != nil && sameEvent(r.event, e) {
			return r.data, nil
		}
	}
	data, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	c.recent[c.next] = encodedEvent{event: e, data: data}
	c.next = (c.next + 1) % len(c.recent)
	return data, nil
}

// sameEvent reports whether a and b are the one event handed to two
// subscribers.
func sameEvent(a, b event.Event) bool {
	if a.Type != b.Type || a.Topic != b.Topic || !a.Time.Equal(b.Time) || len(a.Payload) != len(b.Payload) {
		return false
	}
	return len(a.Payload) == 0 || &a.Payload[0] == &b.Payload[0]
}

// replayFrom replays the entries of a session that follow one entry, which is
// what ?since=<entry_id> asks for. The entry names the session, so a client
// that knows where it stopped needs nothing else.
func (s *Server) replayFrom(ctx context.Context, conn *websocket.Conn, entryID string) error {
	if s.deps.Store == nil {
		return notFoundf("entry %s not found", entryID)
	}
	entry, err := s.deps.Store.Entry(ctx, entryID)
	if err != nil {
		return err
	}
	return s.replaySession(ctx, conn, entry.SessionID, entryID)
}

// replaySession sends the session's path, from the root or from the entry
// after since, as session.message events on this connection alone. It writes
// to the socket rather than through the subscription, so that a long history
// cannot overrun the subscriber buffer and be dropped as if the client were
// slow.
func (s *Server) replaySession(ctx context.Context, conn *websocket.Conn, sessionID, since string) error {
	if sessionID == "" {
		return invalidf("session_id is required to replay a session")
	}
	if s.deps.Store == nil {
		return notFoundf("session %s not found", sessionID)
	}
	entries, err := s.tree.Path(ctx, sessionID)
	if err != nil {
		return err
	}
	skipping := since != ""
	for _, e := range entries {
		if skipping {
			skipping = e.ID != since
			continue
		}
		replayed, err := event.New(event.TypeSessionMessage, event.SessionTopic(sessionID), event.SessionMessage{
			Channel:   e.Channel,
			SessionID: sessionID,
			EntryID:   e.ID,
			RunID:     e.RunID,
			ParentID:  e.ParentID,
			Kind:      string(e.Kind),
			CreatedAt: e.CreatedAt,
			Message:   e.Payload,
		})
		if err != nil {
			return err
		}
		data, err := json.Marshal(replayed)
		if err != nil {
			s.log.Error("encode event for the stream", "type", replayed.Type, "error", err)
			continue
		}
		if err := writeFrame(ctx, conn, data); err != nil {
			return err
		}
	}
	if skipping {
		return notFoundf("entry %s is not on the current branch of session %s", since, sessionID)
	}
	return nil
}

// closeWith ends the connection with the status the error deserves, so that a
// client learns why it was cut off.
func (s *Server) closeWith(conn *websocket.Conn, err error) {
	status := websocket.StatusInternalError
	if code, _ := statusOf(err); code != http.StatusInternalServerError {
		status = websocket.StatusPolicyViolation
	}
	if errors.Is(err, store.ErrNotFound) {
		status = websocket.StatusPolicyViolation
	}
	_ = conn.Close(status, truncateReason(err.Error()))
}

// truncateReason keeps a close reason within the 123 bytes the protocol
// allows.
func truncateReason(reason string) string {
	const limit = 120
	if len(reason) <= limit {
		return reason
	}
	return reason[:limit] + "..."
}

// topicsOf splits the comma-separated topics of a query parameter.
func topicsOf(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
