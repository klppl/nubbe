package bouncer

import "fmt"

func handleServiceUserHistoryUsage(ctx *serviceContext, params []string) error {
	username, err := serviceAccountTarget(ctx, params)
	if err != nil {
		return err
	}
	return printHistoryUsage(ctx, username, "")
}

func handleServiceServerHistoryUsage(ctx *serviceContext, params []string) error {
	var expiry string
	if len(params) > 1 {
		return fmt.Errorf("unexpected argument: %v", params[1])
	}
	if len(params) == 1 {
		expiry = params[0]
	}
	return printHistoryUsage(ctx, "", expiry)
}

func printHistoryUsage(ctx *serviceContext, username, expiry string) error {
	usage, err := ctx.adminService().HistoryUsage(ctx, username, expiry)
	if err != nil {
		return err
	}
	for _, row := range usage.Networks {
		ctx.print(fmt.Sprintf("%q / %q: %d messages, %d bytes; would delete %d messages, %d bytes", row.Username, row.Network, row.Messages, row.Bytes, row.ExpiredMessages, row.ExpiredBytes))
	}
	ctx.print(fmt.Sprintf("Total: %d messages, %d bytes; would delete %d messages, %d bytes", usage.Totals.Messages, usage.Totals.Bytes, usage.Totals.ExpiredMessages, usage.Totals.ExpiredBytes))
	return nil
}
