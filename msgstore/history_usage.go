package msgstore

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/klppl/nubbe/database"
)

func FSHistoryUsage(ctx context.Context, root, userID string, cutoff time.Time) ([]database.HistoryUsage, error) {
	cutoffDay := ""
	if !cutoff.IsZero() {
		cutoffDay = cutoff.Format("2006-01-02")
	}
	byNetwork := make(map[[2]string]database.HistoryUsage)
	err := walkHistoryFiles(root, func(path, user, network, day string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if userID != "" && userID != user {
			return nil
		}
		messages, bytes, err := measureHistoryFile(ctx, path)
		if errors.Is(err, fs.ErrNotExist) {
			// Retention may have deleted the file after the directory walk.
			return nil
		}
		if err != nil {
			return err
		}
		key := [2]string{user, network}
		entry := byNetwork[key]
		entry.User = user
		entry.Network = network
		entry.Messages += messages
		entry.Bytes += bytes
		if cutoffDay != "" && day < cutoffDay {
			entry.ExpiredMessages += messages
			entry.ExpiredBytes += bytes
		}
		byNetwork[key] = entry
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	result := make([]database.HistoryUsage, 0, len(byNetwork))
	for _, entry := range byNetwork {
		result = append(result, entry)
	}
	return result, err
}

func measureHistoryFile(ctx context.Context, path string) (messages, bytes int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		line, err := r.ReadSlice('\n')
		bytes += int64(len(line))
		switch err {
		case nil:
			messages++
		case bufio.ErrBufferFull:
		case io.EOF:
			return messages, bytes, nil
		default:
			return 0, 0, err
		}
	}
}
