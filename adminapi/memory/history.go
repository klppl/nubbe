package memory

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

type historyKey struct {
	username  string
	networkID int64
}

// AddHistory stores messages for a network, for tests and previews.
func (s *Service) AddHistory(username string, networkID int64, msgs ...adminapi.HistoryMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.history == nil {
		s.history = make(map[historyKey][]adminapi.HistoryMessage)
	}
	key := historyKey{username, networkID}
	l := append(s.history[key], msgs...)
	slices.SortStableFunc(l, func(a, b adminapi.HistoryMessage) int { return a.Time.Compare(b.Time) })
	s.history[key] = l
}

func (s *Service) networkHistory(username string, networkID int64) ([]adminapi.HistoryMessage, error) {
	entry, ok := s.users[username]
	if !ok {
		return nil, adminapi.ErrNotFound
	}
	if _, ok := entry.networks[networkID]; !ok {
		return nil, adminapi.ErrNotFound
	}
	return s.history[historyKey{username, networkID}], nil
}

func (s *Service) ListHistoryTargets(ctx context.Context, username string, networkID int64) ([]adminapi.HistoryTarget, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	msgs, err := s.networkHistory(username, networkID)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]adminapi.HistoryTarget)
	for _, msg := range msgs {
		latest[strings.ToLower(msg.Target)] = adminapi.HistoryTarget{Name: msg.Target, LatestMessage: msg.Time}
	}
	out := make([]adminapi.HistoryTarget, 0, len(latest))
	for _, t := range latest {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b adminapi.HistoryTarget) int { return b.LatestMessage.Compare(a.LatestMessage) })
	return out, nil
}

func (s *Service) QueryHistory(ctx context.Context, username string, networkID int64, q adminapi.HistoryQuery) ([]adminapi.HistoryMessage, error) {
	if err := q.Normalize(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	msgs, err := s.networkHistory(username, networkID)
	if err != nil {
		return nil, err
	}
	// The cursor is the message's index in the network's history.
	end := len(msgs)
	if q.Cursor != "" {
		i, err := strconv.Atoi(q.Cursor)
		if err != nil || i < 0 || i > len(msgs) {
			return nil, adminapi.InvalidError("invalid history cursor")
		}
		end = i
	}
	var out []adminapi.HistoryMessage
	for i, msg := range msgs[:end] {
		msg.Cursor = strconv.Itoa(i)
		switch {
		case q.Target != "" && !strings.EqualFold(msg.Target, q.Target),
			!q.Before.IsZero() && !msg.Time.Before(q.Before),
			!q.After.IsZero() && !msg.Time.After(q.After),
			q.From != "" && !strings.EqualFold(msg.From, q.From),
			q.Text != "" && !strings.Contains(strings.ToLower(msg.Text), strings.ToLower(q.Text)):
			continue
		}
		out = append(out, msg)
	}
	if len(out) > q.Limit {
		out = out[len(out)-q.Limit:]
	}
	return out, nil
}
