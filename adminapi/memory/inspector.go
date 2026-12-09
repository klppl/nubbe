package memory

import (
	"context"
	"slices"

	"github.com/klppl/nubbe/adminapi"
)

type memoryInspector struct {
	username  string
	networkID int64
	ch        chan adminapi.TrafficLine
}

func (s *Service) InspectTraffic(ctx context.Context, username string, networkID int64) (<-chan adminapi.TrafficLine, error) {
	s.mu.Lock()
	entry, ok := s.users[username]
	if !ok {
		s.mu.Unlock()
		return nil, adminapi.ErrNotFound
	}
	if _, ok := entry.networks[networkID]; networkID != 0 && !ok {
		s.mu.Unlock()
		return nil, adminapi.ErrNotFound
	}
	in := &memoryInspector{username, networkID, make(chan adminapi.TrafficLine, 64)}
	s.inspectors = append(s.inspectors, in)
	s.mu.Unlock()

	out := make(chan adminapi.TrafficLine)
	go func() {
		defer close(out)
		defer func() {
			s.mu.Lock()
			s.inspectors = slices.DeleteFunc(s.inspectors, func(o *memoryInspector) bool { return o == in })
			s.mu.Unlock()
		}()
		for {
			select {
			case line := <-in.ch:
				select {
				case out <- line:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// PublishTraffic feeds a line to the open inspectors of username, for tests
// and previews. It reports how many inspectors received it.
func (s *Service) PublishTraffic(username string, line adminapi.TrafficLine) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, in := range s.inspectors {
		if in.username == username && (in.networkID == 0 || in.networkID == line.NetworkID) {
			select {
			case in.ch <- line:
				n++
			default:
			}
		}
	}
	return n
}
