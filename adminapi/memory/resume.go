package memory

import "github.com/klppl/nubbe/adminapi"

// SetNetworkLastConnect sets the simulated LastConnect of a network, for
// tests and previews.
func (s *Service) SetNetworkLastConnect(username string, id int64, info *adminapi.ConnectInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.users[username]
	if !ok {
		return adminapi.ErrNotFound
	}
	ns, ok := entry.networks[id]
	if !ok {
		return adminapi.ErrNotFound
	}
	if info != nil {
		c := *info
		info = &c
	}
	ns.LastConnect = info
	return nil
}
