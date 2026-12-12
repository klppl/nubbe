package bouncer

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore"
)

func (s *adminService) HistoryUsage(ctx context.Context, username, proposed string) (adminapi.HistoryUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cfg := s.srv.Config()
	expiry := cfg.MessageExpiry
	if proposed == "0" {
		expiry = 0
	} else if proposed != "" {
		var err error
		expiry, err = config.ParseDayDuration(proposed)
		if err != nil || expiry <= 0 {
			return adminapi.HistoryUsage{}, adminapi.InvalidError("expiry must be a positive duration such as 30d, or 0 to disable expiry")
		}
	}

	var users []database.User
	if username != "" {
		user, err := s.getUserRecord(ctx, username)
		if err != nil {
			return adminapi.HistoryUsage{}, err
		}
		users = []database.User{*user}
	} else if cfg.MsgStore.Driver != msgstore.DriverDB {
		var err error
		users, err = s.srv.db.ListUsers(ctx)
		if err != nil {
			return adminapi.HistoryUsage{}, err
		}
	}

	out := adminapi.HistoryUsage{Store: string(cfg.MsgStore.Driver), Networks: []adminapi.HistoryNetwork{}}
	out.ExpirySupported = cfg.MsgStore.Driver != msgstore.DriverMemory
	var cutoff time.Time
	if out.ExpirySupported && expiry > 0 {
		cutoff = time.Now().Add(-expiry)
		if cfg.MsgStore.Driver == msgstore.DriverFS {
			cutoff = time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, cutoff.Location())
		}
		out.Cutoff = &cutoff
	}

	var rows []database.HistoryUsage
	var err error
	switch cfg.MsgStore.Driver {
	case msgstore.DriverDB:
		rows, err = s.srv.db.HistoryUsage(ctx, username, cutoff)
	case msgstore.DriverFS:
		rows, err = s.fsHistoryUsage(ctx, cfg.MsgStore.Source, users, cutoff, username != "")
	case msgstore.DriverMemory:
		rows, err = s.memoryHistoryUsage(ctx, users)
	}
	if err != nil {
		return adminapi.HistoryUsage{}, err
	}
	for _, row := range rows {
		out.Totals.Messages += row.Messages
		out.Totals.Bytes += row.Bytes
		out.Totals.ExpiredMessages += row.ExpiredMessages
		out.Totals.ExpiredBytes += row.ExpiredBytes
		out.Networks = append(out.Networks, adminapi.HistoryNetwork{
			Username: row.User,
			Network:  row.Network,
			HistoryCounts: adminapi.HistoryCounts{
				Messages: row.Messages, Bytes: row.Bytes,
				ExpiredMessages: row.ExpiredMessages, ExpiredBytes: row.ExpiredBytes,
			},
		})
	}
	slices.SortFunc(out.Networks, func(a, b adminapi.HistoryNetwork) int {
		return cmp.Or(cmp.Compare(a.Username, b.Username), cmp.Compare(a.Network, b.Network))
	})
	return out, nil
}

func (s *adminService) fsHistoryUsage(ctx context.Context, root string, users []database.User, cutoff time.Time, scoped bool) ([]database.HistoryUsage, error) {
	names := make(map[string]string)
	networks := make(map[[2]string]string)
	for _, user := range users {
		names[user.HistoryID] = user.Username
		list, err := s.srv.db.ListNetworks(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		for _, net := range list {
			networks[[2]string{user.HistoryID, net.HistoryID}] = net.GetName()
		}
	}
	var id string
	if scoped {
		id = users[0].HistoryID
		if id == "" {
			return nil, nil
		}
	}
	rows, err := msgstore.FSHistoryUsage(ctx, msgstore.FSHistoryRoot(root), id, cutoff)
	if err != nil {
		return nil, err
	}
	for i, row := range rows {
		if user, ok := names[row.User]; ok {
			rows[i].User = user
		}
		if name, ok := networks[[2]string{row.User, row.Network}]; ok {
			rows[i].Network = name
		}
	}
	return rows, nil
}

func (s *adminService) memoryHistoryUsage(ctx context.Context, users []database.User) ([]database.HistoryUsage, error) {
	var rows []database.HistoryUsage
	for _, record := range users {
		u := s.srv.getUser(record.Username)
		if u == nil {
			continue
		}
		entries, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) ([]database.HistoryUsage, error) {
			store, ok := u.msgStore.(interface {
				HistoryUsage(*database.Network) (int64, int64)
			})
			if !ok {
				return nil, nil
			}
			result := make([]database.HistoryUsage, 0, len(u.networks))
			for _, network := range u.networks {
				messages, bytes := store.HistoryUsage(&network.Network)
				result = append(result, database.HistoryUsage{User: record.Username, Network: network.GetName(), Messages: messages, Bytes: bytes})
			}
			return result, nil
		})
		if err != nil {
			return nil, err
		}
		rows = append(rows, entries...)
	}
	return rows, nil
}
