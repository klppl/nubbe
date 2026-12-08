package adminapi

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/klppl/nubbe/xirc"
)

// MaxConnectCommands is the maximum number of perform/connect commands per network.
const MaxConnectCommands = 20

// ConnectCommandAction selects an indexed edit operation on a network's ordered
// perform (connect) command list.
type ConnectCommandAction string

const (
	ConnectCommandAdd     ConnectCommandAction = "add"
	ConnectCommandRemove  ConnectCommandAction = "remove"
	ConnectCommandMove    ConnectCommandAction = "move"
	ConnectCommandClear   ConnectCommandAction = "clear"
	ConnectCommandReplace ConnectCommandAction = "replace"
)

// ConnectCommandEdit describes an ordered edit to a network's connect/perform
// commands. Indices are 0-based.
type ConnectCommandEdit struct {
	Action ConnectCommandAction
	// Command is the raw IRC command string for ConnectCommandAdd.
	Command string
	// Index is the 0-based position for Remove, Move (source), or optional
	// insertion index for Add (nil appends to the end).
	Index *int
	// ToIndex is the 0-based destination index for Move.
	ToIndex int
	// Commands is the full replacement list for ConnectCommandReplace.
	Commands []string
}

// PerformService manages ordered post-connect perform commands for a network.
type PerformService interface {
	// EditConnectCommands atomically edits a network's ordered perform command
	// list without exposing unredacted commands, returning the updated
	// redacted command list.
	EditConnectCommands(ctx context.Context, username string, networkID int64, edit ConnectCommandEdit) ([]string, error)
}

// ValidateConnectCommands trims empty lines, checks count and parses each
// command as a valid raw IRC line.
func ValidateConnectCommands(raw []string) ([]string, error) {
	var cmds []string
	for _, cmd := range raw {
		if cmd = strings.TrimSpace(cmd); cmd != "" {
			cmds = append(cmds, cmd)
		}
	}
	if len(cmds) > MaxConnectCommands {
		return nil, InvalidError(fmt.Sprintf("too many connect commands (maximum %d)", MaxConnectCommands))
	}
	for i, cmd := range cmds {
		if strings.ContainsAny(cmd, "\r\n") {
			return nil, InvalidError(fmt.Sprintf("connect command %d must be a single line", i+1))
		}
		if _, err := xirc.ParseMessage(cmd); err != nil {
			return nil, InvalidError(fmt.Sprintf("connect command %d must be a valid raw IRC command string", i+1))
		}
	}
	return cmds, nil
}

// ApplyConnectCommandEdit validates and applies edit to a copy of current,
// returning the updated unredacted slice.
func ApplyConnectCommandEdit(current []string, edit ConnectCommandEdit) ([]string, error) {
	cmds := slices.Clone(current)
	switch edit.Action {
	case ConnectCommandAdd:
		cmd := strings.TrimSpace(edit.Command)
		if cmd == "" {
			return nil, InvalidError("connect command cannot be empty")
		}
		if strings.ContainsAny(cmd, "\r\n") {
			return nil, InvalidError("connect command must be a single line")
		}
		if _, err := xirc.ParseMessage(cmd); err != nil {
			return nil, InvalidError("connect command must be a valid raw IRC command string")
		}
		if len(cmds) >= MaxConnectCommands {
			return nil, InvalidError(fmt.Sprintf("too many connect commands (maximum %d)", MaxConnectCommands))
		}
		if edit.Index == nil {
			cmds = append(cmds, cmd)
		} else {
			idx := *edit.Index
			if idx < 0 || idx > len(cmds) {
				return nil, InvalidError(fmt.Sprintf("insert index %d out of range (0..%d)", idx, len(cmds)))
			}
			cmds = slices.Insert(cmds, idx, cmd)
		}
		return cmds, nil

	case ConnectCommandRemove:
		if edit.Index == nil {
			return nil, InvalidError("index is required for remove")
		}
		idx := *edit.Index
		if idx < 0 || idx >= len(cmds) {
			return nil, InvalidError(fmt.Sprintf("connect command index %d out of range", idx))
		}
		return slices.Delete(cmds, idx, idx+1), nil

	case ConnectCommandMove:
		if edit.Index == nil {
			return nil, InvalidError("index is required for move")
		}
		from, to := *edit.Index, edit.ToIndex
		if from < 0 || from >= len(cmds) {
			return nil, InvalidError(fmt.Sprintf("source index %d out of range", from))
		}
		if to < 0 || to >= len(cmds) {
			return nil, InvalidError(fmt.Sprintf("destination index %d out of range", to))
		}
		if from == to {
			return cmds, nil
		}
		item := cmds[from]
		cmds = slices.Delete(cmds, from, from+1)
		cmds = slices.Insert(cmds, to, item)
		return cmds, nil

	case ConnectCommandClear:
		return nil, nil

	case ConnectCommandReplace:
		return ValidateConnectCommands(edit.Commands)

	default:
		return nil, InvalidError(fmt.Sprintf("unknown connect command action %q", edit.Action))
	}
}
