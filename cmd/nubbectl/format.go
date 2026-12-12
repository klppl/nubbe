package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

func writeIndentedJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newTabWriter(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}

func formatActionResult(w io.Writer, format, text string, jsonObj any) error {
	if format == "json" {
		return writeIndentedJSON(w, jsonObj)
	}
	_, err := fmt.Fprintln(w, text)
	return err
}

func formatServerStatus(w io.Writer, format string, st *adminapi.ServerStatus) error {
	if format == "json" {
		return writeIndentedJSON(w, httpapi.FromServerStatus(*st))
	}
	tw := newTabWriter(w)
	fmt.Fprintf(tw, "Hostname:\t%s\n", st.Hostname)
	fmt.Fprintf(tw, "Version:\t%s\n", st.Version)
	if !st.StartedAt.IsZero() {
		fmt.Fprintf(tw, "Started:\t%s\n", st.StartedAt.UTC().Format(time.RFC3339))
		uptime := time.Since(st.StartedAt).Truncate(time.Second)
		if uptime < 0 {
			uptime = 0
		}
		fmt.Fprintf(tw, "Uptime:\t%s\n", uptime)
	}
	fmt.Fprintf(tw, "Users:\t%d\n", st.Users)
	fmt.Fprintf(tw, "Downstreams:\t%d\n", st.Downstreams)
	fmt.Fprintf(tw, "Upstreams:\t%d\n", st.Upstreams)
	return tw.Flush()
}

func formatUsers(w io.Writer, format string, users []adminapi.UserStatus) error {
	if format == "json" {
		dtos := make([]httpapi.UserStatus, len(users))
		for i, u := range users {
			dtos[i] = httpapi.FromUserStatus(u)
		}
		return writeIndentedJSON(w, dtos)
	}
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "USERNAME\tADMIN\tENABLED\tNICK\tNETWORKS\tCLIENTS")
	for _, u := range users {
		connected := 0
		for _, n := range u.Networks {
			if n.State == adminapi.Connected {
				connected++
			}
		}
		nick := u.Nick
		if nick == "" {
			nick = "-"
		}
		fmt.Fprintf(tw, "%s\t%t\t%t\t%s\t%d/%d\t%d\n",
			u.Username, u.Admin, u.Enabled, nick, connected, len(u.Networks), u.DownstreamCount)
	}
	return tw.Flush()
}

func formatUserShow(w io.Writer, format string, st *adminapi.UserStatus) error {
	if format == "json" {
		return writeIndentedJSON(w, httpapi.FromUserStatus(*st))
	}
	tw := newTabWriter(w)
	fmt.Fprintf(tw, "Username:\t%s\n", st.Username)
	fmt.Fprintf(tw, "Admin:\t%t\n", st.Admin)
	fmt.Fprintf(tw, "Enabled:\t%t\n", st.Enabled)
	if st.Nick != "" {
		fmt.Fprintf(tw, "Nick:\t%s\n", st.Nick)
	}
	if st.Realname != "" {
		fmt.Fprintf(tw, "Realname:\t%s\n", st.Realname)
	}
	if st.MaxNetworks < 0 {
		fmt.Fprintf(tw, "MaxNetworks:\tdefault (-1)\n")
	} else {
		fmt.Fprintf(tw, "MaxNetworks:\t%d\n", st.MaxNetworks)
	}
	if st.AwayMessage != "" {
		fmt.Fprintf(tw, "AwayMessage:\t%s\n", st.AwayMessage)
	}
	if st.AwayDelay > 0 {
		fmt.Fprintf(tw, "AwayDelay:\t%ds\n", st.AwayDelay)
	}
	if st.AwayNick != "" {
		fmt.Fprintf(tw, "AwayNick:\t%s\n", st.AwayNick)
	}
	if st.Buffextras {
		fmt.Fprintf(tw, "Buffextras:\ttrue\n")
	}
	if !st.CreatedAt.IsZero() {
		fmt.Fprintf(tw, "Created:\t%s\n", st.CreatedAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(tw, "Downstreams:\t%d\n", st.DownstreamCount)
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(st.Networks) > 0 {
		fmt.Fprintln(w)
		return formatNetworks(w, "text", st.Networks)
	}
	return nil
}

func formatUserCreated(w io.Writer, format string, u *adminapi.User) error {
	if format == "json" {
		return writeIndentedJSON(w, httpapi.FromUser(*u))
	}
	_, err := fmt.Fprintf(w, "created user %s (admin=%t enabled=%t)\n", u.Username, u.Admin, u.Enabled)
	return err
}

func formatNetworks(w io.Writer, format string, nets []adminapi.NetworkStatus) error {
	if format == "json" {
		dtos := make([]httpapi.NetworkStatus, len(nets))
		for i, n := range nets {
			dtos[i] = httpapi.FromNetworkStatus(n)
		}
		return writeIndentedJSON(w, dtos)
	}
	tw := newTabWriter(w)
	fmt.Fprintln(tw, "ID\tNAME\tADDR\tSTATE\tCHANNELS\tENABLED\tLAST ERROR")
	for _, n := range nets {
		name := n.Name
		if name == "" {
			name = "-"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%d\t%t\t%s\n",
			n.ID, name, n.Addr, n.State, n.Channels, n.Enabled, n.LastError)
	}
	return tw.Flush()
}

func formatNetworkShow(w io.Writer, format string, n *adminapi.NetworkStatus) error {
	if format == "json" {
		return writeIndentedJSON(w, httpapi.FromNetworkStatus(*n))
	}
	tw := newTabWriter(w)
	fmt.Fprintf(tw, "ID:\t%d\n", n.ID)
	if n.Name != "" {
		fmt.Fprintf(tw, "Name:\t%s\n", n.Name)
	}
	fmt.Fprintf(tw, "Addr:\t%s\n", n.Addr)
	fmt.Fprintf(tw, "State:\t%s\n", n.State)
	fmt.Fprintf(tw, "Enabled:\t%t\n", n.Enabled)
	fmt.Fprintf(tw, "AutoAway:\t%t\n", n.AutoAway)
	if n.AwayMessage != "" {
		fmt.Fprintf(tw, "AwayMessage:\t%s\n", n.AwayMessage)
	}
	if n.AwayDelay >= 0 {
		fmt.Fprintf(tw, "AwayDelay:\t%ds\n", n.AwayDelay)
	}
	if n.AwayNick != "" {
		fmt.Fprintf(tw, "AwayNick:\t%s\n", n.AwayNick)
	}
	if n.Buffextras != nil {
		fmt.Fprintf(tw, "Buffextras:\t%t\n", *n.Buffextras)
	}
	if n.Nick != "" {
		fmt.Fprintf(tw, "Nick:\t%s\n", n.Nick)
	}
	if n.Username != "" {
		fmt.Fprintf(tw, "Username:\t%s\n", n.Username)
	}
	if n.Realname != "" {
		fmt.Fprintf(tw, "Realname:\t%s\n", n.Realname)
	}
	if n.HasPass {
		fmt.Fprintf(tw, "Pass:\t(set)\n")
	}
	if n.CertFP != "" {
		fmt.Fprintf(tw, "CertFP:\t%s\n", n.CertFP)
	}
	if n.TLSInsecureSkipVerify {
		fmt.Fprintf(tw, "TLSInsecureSkipVerify:\ttrue\n")
	}
	if n.Proxy != "" {
		fmt.Fprintf(tw, "Proxy:\t%s\n", n.Proxy)
	}
	if n.HasConnectCommands {
		fmt.Fprintln(tw, "ConnectCommands:\t(set)")
	}
	fmt.Fprintf(tw, "Channels:\t%d\n", n.Channels)
	if !n.ConnectedSince.IsZero() {
		fmt.Fprintf(tw, "ConnectedSince:\t%s\n", n.ConnectedSince.UTC().Format(time.RFC3339))
	}
	if n.LastError != "" {
		fmt.Fprintf(tw, "LastError:\t%s\n", n.LastError)
	}
	if n.LastConnect != nil {
		fmt.Fprintf(tw, "LastConnect:\t%s\n", n.LastConnect.Summary())
	}
	return tw.Flush()
}

func formatNetworkCreated(w io.Writer, format string, n *adminapi.Network) error {
	if format == "json" {
		return writeIndentedJSON(w, httpapi.FromNetwork(*n))
	}
	label := n.Addr
	if n.Name != "" {
		label = n.Name + " (" + n.Addr + ")"
	}
	_, err := fmt.Fprintf(w, "created network %d: %s\n", n.ID, label)
	return err
}

func formatLogs(w io.Writer, format string, recs []adminapi.LogRecord) error {
	if format == "json" {
		dtos := make([]httpapi.LogRecord, len(recs))
		for i, r := range recs {
			dtos[i] = httpapi.FromLogRecord(r)
		}
		return writeIndentedJSON(w, dtos)
	}
	tw := newTabWriter(w)
	for _, r := range recs {
		ts := "-"
		if !r.Time.IsZero() {
			ts = r.Time.UTC().Format(time.RFC3339)
		}
		var attrs string
		if len(r.Attrs) > 0 {
			keys := make([]string, 0, len(r.Attrs))
			for k := range r.Attrs {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			parts := make([]string, len(keys))
			for i, k := range keys {
				parts[i] = fmt.Sprintf("%s=%s", k, r.Attrs[k])
			}
			attrs = strings.Join(parts, " ")
		}
		if attrs != "" {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", ts, r.Level.String(), r.Message, attrs)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", ts, r.Level.String(), r.Message)
		}
	}
	return tw.Flush()
}
