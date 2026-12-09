package bouncer

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/fileupload"
)

// BouncerServ "history" commands. They read the caller's own history only.

const (
	serviceHistorySearchLimit    = 20
	serviceHistorySearchMaxLimit = 100
	// serviceHistorySummaryLines is how many lines "history export" shows
	// when uploads are disabled.
	serviceHistorySummaryLines = 10
)

func handleServiceHistoryTargets(ctx *serviceContext, params []string) error {
	fs := newFlagSet()
	netName := fs.String("network", "", "")
	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}
	net, err := getNetworkFromFlag(ctx, *netName)
	if err != nil {
		return err
	}
	targets, err := ctx.adminService().ListHistoryTargets(ctx, ctx.user.Username, net.ID)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		ctx.print("No stored history.")
		return nil
	}
	for _, t := range targets {
		ctx.print(fmt.Sprintf("%s (latest %s)", t.Name, t.LatestMessage.UTC().Format("2006-01-02 15:04")))
	}
	return nil
}

func handleServiceHistorySearch(ctx *serviceContext, params []string) error {
	fs := newFlagSet()
	netName := fs.String("network", "", "")
	in := fs.String("in", "", "")
	from := fs.String("from", "", "")
	limit := fs.Int("limit", serviceHistorySearchLimit, "")
	if err := fs.Parse(params); err != nil {
		return err
	}
	if *limit <= 0 || *limit > serviceHistorySearchMaxLimit {
		return fmt.Errorf("-limit must be between 1 and %d", serviceHistorySearchMaxLimit)
	}
	text := strings.Join(fs.Args(), " ")
	if text == "" && *from == "" {
		return fmt.Errorf("search text or -from is required")
	}
	net, err := getNetworkFromFlag(ctx, *netName)
	if err != nil {
		return err
	}
	msgs, err := ctx.adminService().QueryHistory(ctx, ctx.user.Username, net.ID, adminapi.HistoryQuery{
		Target: *in,
		Text:   text,
		From:   *from,
		Limit:  *limit,
	})
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		ctx.print("No matching messages.")
		return nil
	}
	for _, msg := range msgs {
		ctx.print(adminapi.FormatHistoryLine(msg, *in == ""))
	}
	ctx.print(fmt.Sprintf("%d matching message(s).", len(msgs)))
	return nil
}

func handleServiceHistoryExport(ctx *serviceContext, params []string) error {
	fs := newFlagSet()
	netName := fs.String("network", "", "")
	format := fs.String("format", "text", "")
	limit := fs.Int("limit", 0, "")
	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("exactly one target is required")
	}
	if *limit < 0 || *limit > adminapi.MaxHistoryExport {
		return fmt.Errorf("-limit must be between 1 and %d", adminapi.MaxHistoryExport)
	}
	target := fs.Arg(0)
	net, err := getNetworkFromFlag(ctx, *netName)
	if err != nil {
		return err
	}
	svc := ctx.adminService()
	var buf bytes.Buffer
	n, err := adminapi.ExportHistory(ctx, svc, ctx.user.Username, net.ID, adminapi.HistoryQuery{Target: target}, *format, *limit, &buf)
	if err != nil {
		return err
	}
	if n == 0 {
		ctx.print(fmt.Sprintf("No stored history for %s.", target))
		return nil
	}

	cfg := ctx.srv.Config()
	if cfg.FileUploader != nil {
		mimeType, ext := "text/plain", "txt"
		if *format == "json" {
			mimeType, ext = "application/json", "json"
		}
		name := historyExportName(net.GetName(), target, ext)
		link, err := fileupload.Store(ctx, cfg.FileUploader, cfg.HTTPIngress, &ctx.user.User, mimeType, name, &buf, int64(buf.Len()))
		if err != nil {
			return fmt.Errorf("failed to store export: %v", err)
		}
		ctx.print(fmt.Sprintf("Exported %d message(s) from %s: %s", n, target, link))
		ctx.print("Anyone with the link can download it. Remove it with \"user delete-upload\" when done.")
		return nil
	}

	// No uploads: summarize, with the newest few lines.
	msgs, err := svc.QueryHistory(ctx, ctx.user.Username, net.ID, adminapi.HistoryQuery{Target: target, Limit: serviceHistorySummaryLines})
	if err != nil {
		return err
	}
	if len(msgs) > 0 {
		ctx.print(fmt.Sprintf("%s: %d message(s) stored, newest %s. Uploads are disabled, so no download link; the newest %d:",
			target, n, msgs[len(msgs)-1].Time.UTC().Format(time.RFC3339), len(msgs)))
	}
	for _, msg := range msgs {
		ctx.print(adminapi.FormatHistoryLine(msg, false))
	}
	ctx.print("Use the web admin History page or \"nubbectl api history export\" for a full export.")
	return nil
}

// historyExportName builds a safe upload file name.
func historyExportName(network, target, ext string) string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
				return r
			}
			return '_'
		}, s)
	}
	return fmt.Sprintf("history-%s-%s-%s.%s", clean(network), clean(strings.TrimLeft(target, "#&")), time.Now().UTC().Format("20060102"), ext)
}
