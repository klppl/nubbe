package bouncer

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/upstreamproxy"
	"github.com/klppl/nubbe/xirc"
)

// adminCallTimeout bounds how long an admin API call waits for a user
// goroutine, in case the caller's context has no deadline.
const adminCallTimeout = 10 * time.Second

// eventUserCall runs fn on the user goroutine. fn must not block: it reports
// its result through a buffered channel owned by the caller.
type eventUserCall struct {
	fn func(ctx context.Context, u *user)
}

// errUserNotRunning is returned by callUser when the user goroutine exited
// before handling the call.
var errUserNotRunning = errors.New("user is not running")

type callResult[T any] struct {
	v   T
	err error
}

// callUser runs fn on u's goroutine and waits for its result. It gives up
// when ctx is done or when the user goroutine exits.
func callUser[T any](ctx context.Context, u *user, fn func(ctx context.Context, u *user) (T, error)) (T, error) {
	var zero T

	ctx, cancel := context.WithTimeout(ctx, adminCallTimeout)
	defer cancel()

	res := make(chan callResult[T], 1)
	ev := eventUserCall{fn: func(ctx context.Context, u *user) {
		v, err := fn(ctx, u)
		res <- callResult[T]{v, err} // buffered, never blocks
	}}

	select {
	case u.events <- ev:
	case <-u.done:
		return zero, errUserNotRunning
	case <-ctx.Done():
		return zero, ctx.Err()
	}

	select {
	case r := <-res:
		return r.v, r.err
	case <-u.done:
		// The call may have completed right before the goroutine exited.
		select {
		case r := <-res:
			return r.v, r.err
		default:
			return zero, errUserNotRunning
		}
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// adminForbiddenError is a policy violation carrying a user-facing message.
// It matches both adminapi.ErrForbidden and adminapi.ErrInvalid, so that
// forms can display the reason.
type adminForbiddenError struct {
	msg string
}

func (e *adminForbiddenError) Error() string { return e.msg }
func (e *adminForbiddenError) Unwrap() []error {
	return []error{adminapi.ErrForbidden, adminapi.ErrInvalid}
}

// adminService implements adminapi.Service. It is the single implementation
// of user and network management: BouncerServ, the web admin UI and the JSON
// API all go through it, so validation and side effects can't drift apart.
type adminService struct {
	srv *Server

	// self is the user whose goroutine the caller is running on, if any
	// (e.g. a BouncerServ command sent by a downstream connection). Calls
	// targeting self run inline: going through callUser would deadlock.
	self *user
	// selfDC is the downstream connection which issued the request, if any.
	// It is kept open when the password of self changes.
	selfDC *downstreamConn
	// busy lists users whose goroutines are blocked waiting for the caller
	// (nested "user run" commands). Calling into them would deadlock.
	busy []*user
}

// errUserBusy is returned when the target user goroutine is blocked waiting
// for the caller.
var errUserBusy = adminapi.InvalidError("this user is busy waiting for the current command to complete")

// adminCall runs fn on u's goroutine: inline if the caller already runs on
// it, through callUser otherwise.
func adminCall[T any](ctx context.Context, s *adminService, u *user, fn func(ctx context.Context, u *user) (T, error)) (T, error) {
	if u == s.self {
		return fn(ctx, u)
	}
	if slices.Contains(s.busy, u) {
		var zero T
		return zero, errUserBusy
	}
	return callUser(ctx, u, fn)
}

// lookupUser returns the running user for username, or nil.
func (s *adminService) lookupUser(username string) *user {
	if s.self != nil && s.self.Username == username {
		return s.self
	}
	return s.srv.getUser(username)
}

var _ adminapi.Service = (*adminService)(nil)

// AdminService returns the administration API backed by this server.
//
// The returned service does not perform authorization: callers (e.g. the web
// admin UI) are responsible for checking that the authenticated user is
// allowed to perform the requested operation.
func (s *Server) AdminService() adminapi.Service {
	return &adminService{srv: s}
}

func (s *adminService) logger() *slog.Logger {
	return s.srv.Logger.With("component", "adminapi")
}

// dummyPasswordHash is compared against when a user doesn't exist, so that
// failed logins take roughly the same time regardless of the username.
var dummyPasswordHash = sync.OnceValue(func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("nubbe-dummy-password"), bcrypt.DefaultCost)
	return h
})

func (s *adminService) Authenticate(ctx context.Context, username, password string) (*adminapi.User, error) {
	if username == "" || password == "" {
		return nil, adminapi.ErrUnauthorized
	}

	plainAuth := s.srv.Config().Auth.Plain
	if plainAuth == nil {
		return nil, adminapi.ErrUnauthorized
	}
	record, identity, err := s.readSessionIdentity(ctx, username, true)
	if err != nil || !record.Enabled {
		bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(password))
		return nil, adminapi.ErrUnauthorized
	}

	// A password hash upgrade can change the digest during authentication.
	// Retry once against the new digest and reject changes to the account itself.
	for range 2 {
		if err := plainAuth.AuthPlain(ctx, s.srv.db, username, password); err != nil {
			s.logger().Info("admin login failed", "username", username, "err", err)
			return nil, adminapi.ErrUnauthorized
		}
		current, currentIdentity, err := s.readSessionIdentity(ctx, username, false)
		if err != nil || identity.AccountID != currentIdentity.AccountID || identity.Generation != currentIdentity.Generation {
			break
		}
		if identity == currentIdentity {
			u := userFromRecord(current)
			u.Session = currentIdentity
			return &u, nil
		}
		identity = currentIdentity
	}
	return nil, adminapi.ErrUnauthorized
}

func (s *adminService) ServerStatus(ctx context.Context) (*adminapi.ServerStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stats := s.srv.Stats()
	upstreams, err := s.connectedUpstreams(ctx)
	if err != nil {
		return nil, err
	}
	return &adminapi.ServerStatus{
		Hostname:    s.srv.Config().Hostname,
		Version:     nubbeVersion(),
		StartedAt:   s.srv.startedAt,
		Users:       stats.Users,
		Downstreams: int(stats.Downstreams),
		Upstreams:   upstreams,
	}, nil
}

// connectedUpstreams counts upstream connections that completed
// registration. The upstreams metric also counts connections that are
// still being set up, which is misleading on a status page.
func (s *adminService) connectedUpstreams(ctx context.Context) (int, error) {
	var users []*user
	s.srv.forEachUser(func(u *user) {
		users = append(users, u)
	})
	total := 0
	for _, u := range users {
		n, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (int, error) {
			n := 0
			for _, net := range u.networks {
				if net.conn != nil {
					n++
				}
			}
			return n, nil
		})
		if errors.Is(err, errUserNotRunning) || errors.Is(err, errUserBusy) {
			continue
		} else if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

func (s *adminService) ListUsers(ctx context.Context) ([]adminapi.UserStatus, error) {
	records, err := s.srv.db.ListUsers(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]adminapi.UserStatus, 0, len(records))
	for i := range records {
		st, err := s.userStatus(ctx, &records[i])
		if err != nil {
			return nil, err
		}
		out = append(out, *st)
	}
	slices.SortFunc(out, func(a, b adminapi.UserStatus) int {
		return strings.Compare(a.Username, b.Username)
	})
	return out, nil
}

func (s *adminService) GetUser(ctx context.Context, username string) (*adminapi.UserStatus, error) {
	record, identity, err := s.readSessionIdentity(ctx, username, false)
	if err != nil {
		return nil, err
	}
	status, err := s.userStatus(ctx, record)
	if err == nil {
		status.Session = identity
	}
	return status, err
}

// userStatus returns the live status of a user if it is running, or its
// status from the DB otherwise. record is used for the latter.
func (s *adminService) userStatus(ctx context.Context, record *database.User) (*adminapi.UserStatus, error) {
	if u := s.lookupUser(record.Username); u != nil {
		st, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (*adminapi.UserStatus, error) {
			return liveUserStatus(u), nil
		})
		// A busy user can't report its live status: fall back to the DB
		if !errors.Is(err, errUserNotRunning) && !errors.Is(err, errUserBusy) {
			return st, err
		}
	}

	networks, err := s.srv.db.ListNetworks(ctx, record.ID)
	if err != nil {
		return nil, err
	}
	st := &adminapi.UserStatus{User: userFromRecord(record)}
	for i := range networks {
		st.Networks = append(st.Networks, dbNetworkStatus(record, &networks[i]))
	}
	sortNetworkStatuses(st.Networks)
	return st, nil
}

func (s *adminService) CreateUser(ctx context.Context, username string, p adminapi.UserParams) (_ *adminapi.User, auditErr error) {
	defer func() { s.recordAudit(ctx, "user.create", username, auditErr) }()
	if err := validateAdminUsername(username); err != nil {
		return nil, err
	}
	if err := checkPasswordParams(p); err != nil {
		return nil, err
	}
	if !p.DisablePassword && (p.Password == nil || *p.Password == "") {
		return nil, adminapi.InvalidError("password is required")
	}
	if p.MaxNetworks != nil && *p.MaxNetworks < -1 {
		return nil, adminapi.InvalidError("max networks must be -1 or greater")
	}

	record := database.NewUser(username)
	if !p.DisablePassword {
		if err := setAdminPassword(record, *p.Password); err != nil {
			return nil, err
		}
	}
	if p.Admin != nil {
		record.Admin = *p.Admin
	}
	if p.Enabled != nil {
		record.Enabled = *p.Enabled
	}
	if p.Nick != nil {
		record.Nick = strings.TrimSpace(*p.Nick)
	}
	if p.Realname != nil {
		record.Realname = strings.TrimSpace(*p.Realname)
	}
	if p.MaxNetworks != nil {
		record.MaxNetworks = *p.MaxNetworks
	}
	if p.AwayMessage != nil {
		v, err := adminapi.ValidateAwayMessage(*p.AwayMessage)
		if err != nil {
			return nil, err
		}
		record.AwayMessage = v
	}
	if p.AwayDelay != nil {
		if err := adminapi.ValidateUserAwayDelay(*p.AwayDelay); err != nil {
			return nil, err
		}
		record.AwayDelay = *p.AwayDelay
	}
	if p.AwayNick != nil {
		v, err := adminapi.ValidateAwayNick(*p.AwayNick)
		if err != nil {
			return nil, err
		}
		record.AwayNick = v
	}
	if p.Buffextras != nil {
		record.Buffextras = *p.Buffextras
	}

	if s.lookupUser(username) != nil {
		return nil, adminapi.InvalidError("username already exists")
	}
	if _, err := s.srv.db.GetUser(ctx, username); err == nil {
		return nil, adminapi.InvalidError("username already exists")
	}

	if _, err := s.srv.createUser(ctx, record); err != nil {
		if s.srv.getUser(username) != nil {
			return nil, adminapi.InvalidError("username already exists")
		}
		return nil, err
	}

	s.logger().Info("user created via admin API", "user", username)
	u := userFromRecord(record)
	return &u, nil
}

func (s *adminService) UpdateUser(ctx context.Context, username string, p adminapi.UserParams) (auditErr error) {
	defer func() {
		if p.Admin != nil {
			action := "user.admin.revoke"
			if *p.Admin {
				action = "user.admin.grant"
			}
			s.recordAudit(ctx, action, username, auditErr)
		}
		if p.Enabled != nil {
			action := "user.disable"
			if *p.Enabled {
				action = "user.enable"
			}
			s.recordAudit(ctx, action, username, auditErr)
		}
		if p.DisablePassword {
			s.recordAudit(ctx, "credentials.password.disable", username, auditErr)
		} else if p.Password != nil {
			s.recordAudit(ctx, "credentials.password.set", username, auditErr)
		}
	}()
	if s.selfDC != nil && s.selfDC.appPassword.ID != "" && (p.Password != nil || p.DisablePassword) {
		return adminapi.ErrForbidden
	}

	if err := adminapi.CheckRevokeOnPasswordChange(p); err != nil {
		return err
	}
	if p.MaxNetworks != nil && *p.MaxNetworks < -1 {
		return adminapi.InvalidError("max networks must be -1 or greater")
	}

	if err := checkPasswordParams(p); err != nil {
		return err
	}

	// Hash outside of the user goroutine: bcrypt is slow.
	var hashed *string
	if p.DisablePassword {
		hashed = new(string)
	} else if p.Password != nil {
		if *p.Password == "" {
			return adminapi.InvalidError("password cannot be empty")
		}
		var tmp database.User
		if err := setAdminPassword(&tmp, *p.Password); err != nil {
			return err
		}
		hashed = &tmp.Password
	}

	update := database.UserUpdate{
		Password: hashed, Admin: p.Admin, Enabled: p.Enabled, MaxNetworks: p.MaxNetworks,
	}
	if p.Nick != nil {
		nick := strings.TrimSpace(*p.Nick)
		update.Nick = &nick
	}
	if p.Realname != nil {
		realname := strings.TrimSpace(*p.Realname)
		update.Realname = &realname
	}
	if p.AwayMessage != nil {
		v, err := adminapi.ValidateAwayMessage(*p.AwayMessage)
		if err != nil {
			return err
		}
		update.AwayMessage = &v
	}
	if p.AwayDelay != nil {
		if err := adminapi.ValidateUserAwayDelay(*p.AwayDelay); err != nil {
			return err
		}
		delay := *p.AwayDelay
		update.AwayDelay = &delay
	}
	if p.AwayNick != nil {
		v, err := adminapi.ValidateAwayNick(*p.AwayNick)
		if err != nil {
			return err
		}
		update.AwayNick = &v
	}
	if p.Buffextras != nil {
		v := *p.Buffextras
		update.Buffextras = &v
	}

	if u := s.lookupUser(username); u != nil {
		_, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (struct{}, error) {
			err := u.updateUser(ctx, update)
			if err == nil && (update.AwayMessage != nil || update.AwayDelay != nil || update.AwayNick != nil) {
				u.forEachUpstream(func(uc *upstreamConn) {
					if uc.awayTimer != nil {
						uc.stopAwayTimer()
						uc.updateAway(ctx)
					}
				})
			}
			// Force clients to re-authenticate with the new password. The
			// connection which issued the change stays open.
			if err == nil && hashed != nil {
				for _, dc := range u.downstreamConns {
					if dc != s.selfDC || p.RevokeAllSessions {
						dc.Close()
					}
				}
			}
			return struct{}{}, err
		})
		if !errors.Is(err, errUserNotRunning) {
			return err
		}
	}

	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return err
	}
	return s.srv.persistUserUpdate(ctx, record.ID, update)
}

func (s *adminService) DeleteUser(ctx context.Context, username string) (auditErr error) {
	async := false
	defer func() {
		if !async {
			s.recordAudit(ctx, "user.delete", username, auditErr)
		}
	}()
	if s.selfDC != nil && s.selfDC.appPassword.ID != "" {
		return adminapi.ErrForbidden
	}

	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return err
	}
	release, err := s.srv.reserveUserDeletion(ctx, record.ID)
	if err != nil {
		return err
	}
	defer func() {
		if !async {
			release()
		}
	}()
	if u := s.lookupUser(username); u != nil {
		if u == s.self {
			async = true
			s.deleteSelf(context.WithoutCancel(ctx), record.ID, release)
			return nil
		}
		if slices.Contains(s.busy, u) {
			return errUserBusy
		}
		ctx, cancel := context.WithTimeout(ctx, adminCallTimeout)
		defer cancel()
		if err := u.stop(ctx); err != nil {
			return fmt.Errorf("failed to stop user: %w", err)
		}
	}

	if err := s.srv.deleteUserRecord(ctx, record.ID, record.HistoryID); err != nil {
		return fmt.Errorf("failed to delete user: %w", err)
	}
	s.srv.forgetDebugTargets(username)
	s.srv.pluginData.invalidate(username)
	s.logger().Info("user deleted via admin API", "user", username)
	return nil
}

// deleteSelf deletes the user the caller is running on. The user goroutine
// can only stop once the caller returns, so the deletion completes
// asynchronously.
func (s *adminService) deleteSelf(ctx context.Context, id int64, release func()) {
	u := s.self
	logger := s.logger()
	go func() {
		defer release()
		if err := u.stop(ctx); err != nil {
			logger.Error("failed to stop user", "user", u.Username, "err", err)
			return
		}
		if err := s.srv.deleteUserRecord(ctx, id, u.HistoryID); err != nil {
			logger.Error("failed to delete user", "user", u.Username, "err", err)
			return
		}
		s.srv.forgetDebugTargets(u.Username)
		s.srv.pluginData.invalidate(u.Username)
		s.recordAudit(ctx, "user.delete", u.Username, nil)
		logger.Info("user deleted itself", "user", u.Username)
	}()
}

func (s *adminService) ListNetworks(ctx context.Context, username string) ([]adminapi.NetworkStatus, error) {
	st, err := s.GetUser(ctx, username)
	if err != nil {
		return nil, err
	}
	if st.Networks == nil {
		return []adminapi.NetworkStatus{}, nil
	}
	return st.Networks, nil
}

func (s *adminService) GetNetwork(ctx context.Context, username string, id int64) (*adminapi.NetworkStatus, error) {
	networks, err := s.ListNetworks(ctx, username)
	if err != nil {
		return nil, err
	}
	for i := range networks {
		if networks[i].ID == id {
			return &networks[i], nil
		}
	}
	return nil, adminapi.ErrNotFound
}

// runningUser returns the running user for username, or an error suitable
// for operations which need a running user.
func (s *adminService) runningUser(ctx context.Context, username string) (*user, error) {
	if u := s.lookupUser(username); u != nil {
		return u, nil
	}
	if _, err := s.getUserRecord(ctx, username); err != nil {
		return nil, err
	}
	return nil, errUserNotLoaded
}

var errUserNotLoaded = adminapi.InvalidError("this user is not loaded by the bouncer; restart nubbed to manage its networks")

func (s *adminService) CreateNetwork(ctx context.Context, username string, p adminapi.NetworkParams) (*adminapi.Network, error) {
	record, err := s.createNetwork(ctx, username, p)
	if err != nil {
		return nil, err
	}
	n := networkFromRecord(record)
	return &n, nil
}

// createNetwork is like CreateNetwork, but returns the stored record.
func (s *adminService) createNetwork(ctx context.Context, username string, p adminapi.NetworkParams) (created *database.Network, auditErr error) {
	defer func() {
		target := username
		if created != nil {
			target = auditNetwork(username, created.ID)
		}
		s.recordAudit(ctx, "network.create", target, auditErr)
	}()
	if p.Addr == nil || strings.TrimSpace(*p.Addr) == "" {
		return nil, adminapi.InvalidError("network address is required")
	}

	record := database.NewNetwork(strings.TrimSpace(*p.Addr))
	if err := applyNetworkParams(record, p); err != nil {
		return nil, err
	}

	u, err := s.runningUser(ctx, username)
	if err != nil {
		return nil, err
	}
	net, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (*database.Network, error) {
		if record.Enabled && !p.IgnoreLimit {
			if err := u.canEnableNewNetwork(); err != nil {
				return nil, adminapi.InvalidError(err.Error())
			}
		}
		if err := u.checkNetwork(record); err != nil {
			return nil, adminapi.InvalidError(err.Error())
		}
		if err := checkUpstreamInsecurePolicy(u.srv.Config().UpstreamInsecure, u.Admin, record); err != nil {
			return nil, &adminForbiddenError{err.Error()}
		}
		network, err := u.createNetwork(ctx, record, false)
		if err != nil {
			return nil, err
		}
		rec := network.Network // copy, the user goroutine owns network
		return &rec, nil
	})
	if errors.Is(err, errUserNotRunning) {
		return nil, errUserNotLoaded
	}
	return net, err
}

func (s *adminService) UpdateNetwork(ctx context.Context, username string, id int64, p adminapi.NetworkParams) error {
	_, err := s.updateNetwork(ctx, username, id, p)
	return err
}

// updateNetwork is like UpdateNetwork, but returns the stored record.
func (s *adminService) updateNetwork(ctx context.Context, username string, id int64, p adminapi.NetworkParams) (_ *database.Network, auditErr error) {
	defer func() { s.recordAudit(ctx, "network.update", auditNetwork(username, id), auditErr) }()
	if p.Addr != nil && strings.TrimSpace(*p.Addr) == "" {
		return nil, adminapi.InvalidError("network address is required")
	}

	u, err := s.runningUser(ctx, username)
	if err != nil {
		return nil, err
	}
	updated, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (*database.Network, error) {
		net := u.getNetworkByID(id)
		if net == nil {
			return nil, adminapi.ErrNotFound
		}

		record := net.Network // copy
		wasEnabled := record.Enabled
		if err := applyNetworkParams(&record, p); err != nil {
			return nil, err
		}

		if !wasEnabled && record.Enabled && !p.IgnoreLimit {
			if err := u.canEnableNewNetwork(); err != nil {
				return nil, adminapi.InvalidError(err.Error())
			}
		}
		if err := u.checkNetwork(&record); err != nil {
			return nil, adminapi.InvalidError(err.Error())
		}
		if err := checkUpstreamInsecurePolicyChange(u.srv.Config().UpstreamInsecure, u.Admin, &net.Network, &record); err != nil {
			return nil, &adminForbiddenError{err.Error()}
		}
		network, err := u.updateNetwork(ctx, &record, false)
		if err != nil {
			return nil, err
		}
		rec := network.Network // copy, the user goroutine owns network
		return &rec, nil
	})
	if errors.Is(err, errUserNotRunning) {
		return nil, errUserNotLoaded
	}
	return updated, err
}

func (s *adminService) EditConnectCommands(ctx context.Context, username string, networkID int64, edit adminapi.ConnectCommandEdit) (_ []string, auditErr error) {
	defer func() { s.recordAudit(ctx, "network.connect-commands", auditNetwork(username, networkID), auditErr) }()
	u, err := s.runningUser(ctx, username)
	if err != nil {
		return nil, err
	}
	redacted, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) ([]string, error) {
		net := u.getNetworkByID(networkID)
		if net == nil {
			return nil, adminapi.ErrNotFound
		}
		updated, err := adminapi.ApplyConnectCommandEdit(net.ConnectCommands, edit)
		if err != nil {
			return nil, err
		}
		record := net.Network
		record.ConnectCommands = updated
		if err := u.srv.db.StoreNetwork(ctx, u.ID, &record); err != nil {
			return nil, err
		}
		net.ConnectCommands = updated
		return xirc.RedactLines(updated), nil
	})
	if errors.Is(err, errUserNotRunning) {
		return nil, errUserNotLoaded
	}
	return redacted, err
}

func (s *adminService) DeleteNetwork(ctx context.Context, username string, id int64) (auditErr error) {
	defer func() { s.recordAudit(ctx, "network.delete", auditNetwork(username, id), auditErr) }()
	u, err := s.runningUser(ctx, username)
	if err != nil {
		return err
	}
	_, err = adminCall(ctx, s, u, func(ctx context.Context, u *user) (struct{}, error) {
		if u.getNetworkByID(id) == nil {
			return struct{}{}, adminapi.ErrNotFound
		}
		return struct{}{}, u.deleteNetwork(ctx, id)
	})
	if errors.Is(err, errUserNotRunning) {
		return errUserNotLoaded
	}
	return err
}

func (s *adminService) RecentLogs(ctx context.Context, limit int, minLevel slog.Level) ([]adminapi.LogRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.srv.Logging == nil {
		return []adminapi.LogRecord{}, nil
	}
	recs := s.srv.Logging.Recent(limit, minLevel)
	out := make([]adminapi.LogRecord, 0, len(recs))
	// Recent returns oldest first, the API wants newest first
	for i := len(recs) - 1; i >= 0; i-- {
		r := recs[i]
		out = append(out, adminapi.LogRecord{
			Time:    r.Time,
			Level:   r.Level,
			Message: r.Message,
			Attrs:   r.Attrs,
		})
	}
	return out, nil
}

func (s *adminService) getUserRecord(ctx context.Context, username string) (*database.User, error) {
	if username == "" {
		return nil, adminapi.ErrNotFound
	}
	record, err := s.srv.db.GetUser(ctx, username)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// The database backends don't expose a typed "not found" error
		return nil, adminapi.ErrNotFound
	}
	return record, nil
}

// liveUserStatus must be called from the user goroutine.
func liveUserStatus(u *user) *adminapi.UserStatus {
	st := &adminapi.UserStatus{
		User:            userFromRecord(&u.User),
		DownstreamCount: len(u.downstreamConns),
		Networks:        make([]adminapi.NetworkStatus, 0, len(u.networks)),
	}
	for _, net := range u.networks {
		ns := adminapi.NetworkStatus{Network: networkFromRecord(&net.Network)}
		switch {
		case !u.Enabled || !net.Enabled:
			ns.State = adminapi.Disabled
		case net.conn != nil:
			ns.State = adminapi.Connected
			ns.Channels = net.conn.channels.Len()
			ns.ConnectedSince = net.connectedAt
		case net.lastError != nil:
			ns.State = adminapi.Disconnected
		default:
			ns.State = adminapi.Connecting
		}
		if net.lastError != nil {
			ns.LastError = net.lastError.Error()
		}
		if net.lastConnect != nil {
			info := *net.lastConnect
			ns.LastConnect = &info
		}
		st.Networks = append(st.Networks, ns)
	}
	sortNetworkStatuses(st.Networks)
	return st
}

func dbNetworkStatus(u *database.User, net *database.Network) adminapi.NetworkStatus {
	state := adminapi.Disconnected
	if !u.Enabled || !net.Enabled {
		state = adminapi.Disabled
	}
	return adminapi.NetworkStatus{
		Network: networkFromRecord(net),
		State:   state,
	}
}

func sortNetworkStatuses(l []adminapi.NetworkStatus) {
	slices.SortFunc(l, func(a, b adminapi.NetworkStatus) int {
		switch {
		case a.ID < b.ID:
			return -1
		case a.ID > b.ID:
			return 1
		default:
			return 0
		}
	})
}

func userFromRecord(record *database.User) adminapi.User {
	return adminapi.User{
		Username:    record.Username,
		Admin:       record.Admin,
		Enabled:     record.Enabled,
		Nick:        record.Nick,
		Realname:    record.Realname,
		MaxNetworks: record.MaxNetworks,
		AwayMessage: record.AwayMessage,
		AwayDelay:   record.AwayDelay,
		AwayNick:    record.AwayNick,
		Buffextras:  record.Buffextras,
		CreatedAt:   record.CreatedAt,
	}
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func networkFromRecord(record *database.Network) adminapi.Network {
	return adminapi.Network{
		ID:                      record.ID,
		Name:                    record.Name,
		Addr:                    record.Addr,
		Nick:                    record.Nick,
		Username:                record.Username,
		Realname:                record.Realname,
		HasPass:                 record.Pass != "",
		HasConnectCommands:      len(record.ConnectCommands) > 0,
		ConnectCommandsRedacted: xirc.RedactLines(record.ConnectCommands),
		CertFP:                  record.CertFP,
		TLSInsecureSkipVerify:   record.TLSInsecureSkipVerify,
		Proxy:                   upstreamproxy.Redact(record.Proxy),
		AutoAway:                record.AutoAway,
		AwayMessage:             record.AwayMessage,
		AwayDelay:               record.AwayDelay,
		AwayNick:                record.AwayNick,
		Buffextras:              cloneBoolPtr(record.Buffextras),
		Enabled:                 record.Enabled,
	}
}

// applyNetworkParams validates p and applies it to record.
func applyNetworkParams(record *database.Network, p adminapi.NetworkParams) error {
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if name == "*" {
			return adminapi.InvalidError(fmt.Sprintf("the network name %q is reserved", name))
		}
		record.Name = name
	}
	if p.Addr != nil {
		addr := strings.TrimSpace(*p.Addr)
		if scheme, _, ok := strings.Cut(addr, "://"); ok {
			switch scheme {
			case "ircs", "irc+insecure", "irc+unix":
			default:
				return adminapi.InvalidError(fmt.Sprintf("unknown scheme %q (supported schemes: ircs, irc+insecure, irc+unix)", scheme))
			}
		}
		record.Addr = addr
	}
	if p.Nick != nil {
		record.Nick = strings.TrimSpace(*p.Nick)
	}
	if p.Username != nil {
		record.Username = strings.TrimSpace(*p.Username)
	}
	if p.Realname != nil {
		record.Realname = strings.TrimSpace(*p.Realname)
	}
	if p.Pass != nil {
		record.Pass = *p.Pass
	}
	if p.ConnectCommands != nil {
		cmds, err := adminapi.ValidateConnectCommands(*p.ConnectCommands)
		if err != nil {
			return err
		}
		record.ConnectCommands = cmds
	}
	if p.CertFP != nil {
		certFP, err := normalizeCertFP(*p.CertFP)
		if err != nil {
			return err
		}
		record.CertFP = certFP
	}
	if p.TLSInsecureSkipVerify != nil {
		record.TLSInsecureSkipVerify = *p.TLSInsecureSkipVerify
	}
	if p.Proxy != nil {
		// The redacted value shown by the interfaces keeps the stored
		// password when it is sent back unchanged.
		if record.Proxy == "" || strings.TrimSpace(*p.Proxy) != upstreamproxy.Redact(record.Proxy) {
			proxyURL, err := upstreamproxy.Parse(*p.Proxy)
			if err != nil {
				return adminapi.InvalidError(err.Error())
			}
			record.Proxy = proxyURL
		}
	}
	if record.Proxy != "" {
		if scheme, _, _ := strings.Cut(record.Addr, "://"); scheme == "irc+unix" || scheme == "unix" {
			return adminapi.InvalidError("a proxy cannot be used with a Unix socket address")
		}
	}
	if p.AutoAway != nil {
		record.AutoAway = *p.AutoAway
	}
	if p.AwayMessage != nil {
		v, err := adminapi.ValidateAwayMessage(*p.AwayMessage)
		if err != nil {
			return err
		}
		record.AwayMessage = v
	}
	if p.AwayDelay != nil {
		if err := adminapi.ValidateNetworkAwayDelay(*p.AwayDelay); err != nil {
			return err
		}
		record.AwayDelay = *p.AwayDelay
	}
	if p.AwayNick != nil {
		v, err := adminapi.ValidateAwayNick(*p.AwayNick)
		if err != nil {
			return err
		}
		record.AwayNick = v
	}
	if p.ClearBuffextras {
		record.Buffextras = nil
	} else if p.Buffextras != nil {
		v := *p.Buffextras
		record.Buffextras = &v
	}
	if p.Enabled != nil {
		record.Enabled = *p.Enabled
	}
	return nil
}

// normalizeCertFP converts a user-supplied certificate fingerprint into the
// stored "sha-256:<hex>" or "sha-512:<hex>" form. Hex digits may be separated
// by colons, and the input may already carry an algorithm prefix (which is
// how existing values are displayed). An empty string clears the pin.
func normalizeCertFP(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	algo := ""
	for _, prefix := range []string{"sha-256:", "sha-512:"} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			algo, s = strings.TrimSuffix(prefix, ":"), rest
		}
	}
	s = strings.ReplaceAll(s, ":", "")
	if _, err := hex.DecodeString(s); err != nil {
		return "", adminapi.InvalidError("the certificate fingerprint must be hex-encoded")
	}
	var want string
	switch len(s) {
	case 0:
		if algo != "" {
			return "", adminapi.InvalidError("the certificate fingerprint must be a SHA256 or SHA512 hash")
		}
		return "", nil
	case 64:
		want = "sha-256"
	case 128:
		want = "sha-512"
	}
	if want == "" || (algo != "" && algo != want) {
		return "", adminapi.InvalidError("the certificate fingerprint must be a SHA256 or SHA512 hash")
	}
	return want + ":" + s, nil
}

func checkPasswordParams(p adminapi.UserParams) error {
	if p.DisablePassword && p.Password != nil && *p.Password != "" {
		return adminapi.InvalidError("password and disable-password are mutually exclusive")
	}
	return nil
}

func setAdminPassword(record *database.User, password string) error {
	// bcrypt rejects longer passwords, and SetPassword doesn't wrap the error
	if len(password) > 72 {
		return adminapi.InvalidError("password must be at most 72 bytes")
	}
	return record.SetPassword(password)
}

func validateAdminUsername(username string) error {
	if username == "" {
		return adminapi.InvalidError("username is required")
	}
	if len(username) > 64 {
		return adminapi.InvalidError("username must be at most 64 characters")
	}
	for _, r := range username {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`/\@`, r) {
			return adminapi.InvalidError("username contains invalid characters")
		}
	}
	return nil
}

// nubbeVersion returns the module version from the build info, or "dev".
// Version is the release version. Builds without VCS information (e.g.
// container images) set it with -ldflags "-X github.com/klppl/nubbe/internal/bouncer.Version=…".
var Version string

func nubbeVersion() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}
