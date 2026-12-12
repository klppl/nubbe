package plugin

import (
	"fmt"
	"slices"
	"strings"
)

// TakeNetworkFlag reads -network or -n, including the =value forms, at the
// front of args. A count of zero means args starts with something else.
func TakeNetworkFlag(args []string) (value string, count int, err error) {
	if len(args) == 0 || !strings.HasPrefix(args[0], "-") {
		return "", 0, nil
	}
	name, value, inline := strings.Cut(strings.TrimLeft(args[0], "-"), "=")
	if name != "network" && name != "n" {
		return "", 0, nil
	}
	if inline {
		return value, 1, nil
	}
	if len(args) < 2 {
		return "", 0, fmt.Errorf("flag needs an argument: %s", args[0])
	}
	return args[1], 2, nil
}

// NetworkArg resolves an optional leading -network or -n flag, falling back
// to the client's bound network. Commands using this form require a network.
func NetworkArg(cc *CommandContext, args []string) (string, []string, error) {
	network := cc.Network
	if len(args) > 0 && (args[0] == "-network" || args[0] == "-n") {
		value, count, err := TakeNetworkFlag(args)
		if err != nil {
			return "", nil, fmt.Errorf("flag -network requires a value")
		}
		if err := ValidateNetworkArg(cc, value); err != nil {
			return "", nil, err
		}
		network, args = value, args[count:]
	}
	if network == "" {
		return "", nil, fmt.Errorf("no network: connect to a network or pass -network <name>")
	}
	return network, args, nil
}

// ValidateNetworkArg checks an explicitly selected network.
func ValidateNetworkArg(cc *CommandContext, network string) error {
	if cc.Host != nil && !slices.Contains(cc.Host.Networks(cc.User), network) {
		return fmt.Errorf("unknown network %q", network)
	}
	return nil
}

// RequiredNetworkFlags parses options in any position, rejects other flags,
// and falls back to the client's bound network.
func RequiredNetworkFlags(cc *CommandContext, args []string) (network string, rest []string, err error) {
	var selected string
	for len(args) > 0 {
		value, consumed, err := TakeNetworkFlag(args)
		if err != nil {
			return "", nil, fmt.Errorf("flag needs an argument: -network")
		}
		if consumed > 0 {
			selected, args = value, args[consumed:]
			continue
		}
		if strings.HasPrefix(args[0], "-") {
			return "", nil, fmt.Errorf("unknown flag %q", args[0])
		}
		rest, args = append(rest, args[0]), args[1:]
	}
	if selected != "" {
		if err := ValidateNetworkArg(cc, selected); err != nil {
			return "", nil, err
		}
		return selected, rest, nil
	}
	if cc.Network == "" {
		return "", nil, fmt.Errorf("no network selected: use -network name")
	}
	return cc.Network, rest, nil
}
