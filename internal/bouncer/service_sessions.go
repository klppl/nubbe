package bouncer

import (
	"fmt"
	"time"
)

func serviceAccountTarget(ctx *serviceContext, params []string) (string, error) {
	if len(params) > 1 {
		return "", fmt.Errorf("expected at most one username")
	}
	if len(params) == 1 && ctx.admin {
		return params[0], nil
	}
	if ctx.user == nil {
		return "", fmt.Errorf("a username is required")
	}
	if len(params) == 1 && params[0] != ctx.user.Username {
		return "", fmt.Errorf("administrator privileges are required to manage other accounts")
	}
	return ctx.user.Username, nil
}

func handleServiceUserSessions(ctx *serviceContext, params []string) error {
	username, err := serviceAccountTarget(ctx, params)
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

func handleServiceUserRevokeSession(ctx *serviceContext, params []string) error {
	if len(params) == 0 {
		return fmt.Errorf("a session ID or all is required")
	}
	username, err := serviceAccountTarget(ctx, params[1:])
	if err != nil {
		return err
	}
	count, err := ctx.adminService().RevokeSessions(ctx, username, params[0])
	if err != nil {
		return err
	}
	ctx.print(fmt.Sprintf("Revoked %d session(s).", count))
	return nil
}
