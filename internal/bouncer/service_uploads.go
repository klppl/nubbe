package bouncer

import "fmt"

func handleServiceUserUploads(ctx *serviceContext, params []string) error {
	username, err := serviceAccountTarget(ctx, params)
	if err != nil {
		return err
	}
	return printUploadUsage(ctx, username)
}

func handleServiceServerUploads(ctx *serviceContext, params []string) error {
	if len(params) != 0 {
		return fmt.Errorf("unexpected argument: %v", params[0])
	}
	return printUploadUsage(ctx, "")
}

func printUploadUsage(ctx *serviceContext, username string) error {
	usage, err := ctx.adminService().Uploads(ctx, username)
	if err != nil {
		return err
	}
	for _, file := range usage.Files {
		ctx.print(fmt.Sprintf("%q %d bytes %s", file.ID, file.Bytes, file.URL))
	}
	if usage.QuotaBytes > 0 {
		ctx.print(fmt.Sprintf("%d file(s), %d of %d bytes used.", usage.Count, usage.Bytes, usage.QuotaBytes))
	} else {
		ctx.print(fmt.Sprintf("%d file(s), %d bytes used.", usage.Count, usage.Bytes))
	}
	return nil
}

func handleServiceUserDeleteUpload(ctx *serviceContext, params []string) error {
	if len(params) == 0 {
		return fmt.Errorf("an upload ID is required")
	}
	username, err := serviceAccountTarget(ctx, params[1:])
	if err != nil {
		return err
	}
	if err := ctx.adminService().DeleteUpload(ctx, username, params[0]); err != nil {
		return err
	}
	ctx.print("Upload deleted.")
	return nil
}
