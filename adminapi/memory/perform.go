package memory

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/xirc"
)

func (s *Service) EditConnectCommands(ctx context.Context, username string, networkID int64, edit adminapi.ConnectCommandEdit) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.users[username]
	if !ok {
		return nil, adminapi.ErrNotFound
	}
	ns, ok := entry.networks[networkID]
	if !ok {
		return nil, adminapi.ErrNotFound
	}

	updated, err := adminapi.ApplyConnectCommandEdit(entry.connectCommands[networkID], edit)
	if err != nil {
		return nil, err
	}
	if entry.connectCommands == nil {
		entry.connectCommands = make(map[int64][]string)
	}
	entry.connectCommands[networkID] = updated
	redacted := xirc.RedactLines(updated)
	ns.HasConnectCommands = len(updated) > 0
	ns.ConnectCommandsRedacted = redacted
	return redacted, nil
}
