package bouncer

import (
	"fmt"
	"time"
)

func serviceAccountTarget(ctx *serviceContext, args []string) (string, error) {
	if len(args) > 1 {
		return "", fmt.Errorf("expected at most one username")
	}
	if len(args) == 1 && ctx.admin {
		return args[0], nil
	}
	if ctx.user == nil {
		return "", fmt.Errorf("a username is required")
	}
	if len(args) == 1 && args[0] != ctx.user.Username {
		return "", fmt.Errorf("administrator privileges are required to manage other accounts")
	}
	return ctx.user.Username, nil
}

func handleUserSessions(ctx *serviceContext, args []string) error {
	username, err := serviceAccountTarget(ctx, args)
	if err != nil {
		return err
	}
	sessions, err := ctx.adminService().ListSessions(ctx, username)
	if err != nil {
		return serviceUserError(err, username)
	}
	if len(sessions) == 0 {
		ctx.print("No active sessions.")
	}
	for _, session := range sessions {
		var credential string
		if session.AppPasswordName != "" {
			credential = fmt.Sprintf(" app-password=%q", session.AppPasswordName)
		}
		ctx.print(fmt.Sprintf("%s %s client=%q ip=%q since=%s%s", session.ID, session.Kind,
			session.ClientName, session.IP, session.Since.UTC().Format(time.RFC3339), credential))
	}
	return nil
}

func handleUserRevokeSession(ctx *serviceContext, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("a session ID or all is required")
	}
	username, err := serviceAccountTarget(ctx, args[1:])
	if err != nil {
		return err
	}
	count, err := ctx.adminService().RevokeSessions(ctx, username, args[0])
	if err != nil {
		return err
	}
	ctx.print(fmt.Sprintf("Revoked %d session(s).", count))
	return nil
}
