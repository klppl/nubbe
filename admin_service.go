package nubbe

import (
	"context"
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

type adminService struct {
	srv *Server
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

	record, err := s.srv.db.GetUser(ctx, username)
	if err != nil {
		bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(password))
		s.logger().Debug("admin login failed", "username", username, "err", err)
		return nil, adminapi.ErrUnauthorized
	}

	plainAuth := s.srv.Config().Auth.Plain
	if plainAuth == nil {
		return nil, adminapi.ErrUnauthorized
	}
	if err := plainAuth.AuthPlain(ctx, s.srv.db, username, password); err != nil {
		s.logger().Info("admin login failed", "username", username, "err", err)
		return nil, adminapi.ErrUnauthorized
	}

	// Re-read the record: AuthPlain may have upgraded the password hash, and
	// the user may have been updated concurrently.
	record, err = s.srv.db.GetUser(ctx, username)
	if err != nil {
		return nil, adminapi.ErrUnauthorized
	}
	if !record.Enabled {
		s.logger().Info("admin login failed", "username", username, "err", "user is disabled")
		return nil, adminapi.ErrUnauthorized
	}

	u := userFromRecord(record)
	return &u, nil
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
		n, err := callUser(ctx, u, func(ctx context.Context, u *user) (int, error) {
			n := 0
			for _, net := range u.networks {
				if net.conn != nil {
					n++
				}
			}
			return n, nil
		})
		if errors.Is(err, errUserNotRunning) {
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
	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return nil, err
	}
	return s.userStatus(ctx, record)
}

// userStatus returns the live status of a user if it is running, or its
// status from the DB otherwise. record is used for the latter.
func (s *adminService) userStatus(ctx context.Context, record *database.User) (*adminapi.UserStatus, error) {
	if u := s.srv.getUser(record.Username); u != nil {
		st, err := callUser(ctx, u, func(ctx context.Context, u *user) (*adminapi.UserStatus, error) {
			return liveUserStatus(u), nil
		})
		if !errors.Is(err, errUserNotRunning) {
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

func (s *adminService) CreateUser(ctx context.Context, username string, p adminapi.UserParams) (*adminapi.User, error) {
	if err := validateAdminUsername(username); err != nil {
		return nil, err
	}
	if p.Password == nil || *p.Password == "" {
		return nil, adminapi.InvalidError("password is required")
	}
	if p.MaxNetworks != nil && *p.MaxNetworks < -1 {
		return nil, adminapi.InvalidError("max networks must be -1 or greater")
	}

	record := database.NewUser(username)
	if err := setAdminPassword(record, *p.Password); err != nil {
		return nil, err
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

	if s.srv.getUser(username) != nil {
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

func (s *adminService) UpdateUser(ctx context.Context, username string, p adminapi.UserParams) error {
	if p.MaxNetworks != nil && *p.MaxNetworks < -1 {
		return adminapi.InvalidError("max networks must be -1 or greater")
	}

	// Hash outside of the user goroutine: bcrypt is slow.
	var hashed *string
	if p.Password != nil {
		if *p.Password == "" {
			return adminapi.InvalidError("password cannot be empty")
		}
		var tmp database.User
		if err := setAdminPassword(&tmp, *p.Password); err != nil {
			return err
		}
		hashed = &tmp.Password
	}

	if (p.Admin != nil && !*p.Admin) || (p.Enabled != nil && !*p.Enabled) {
		if err := s.checkNotLastAdmin(ctx, username); err != nil {
			return err
		}
	}

	apply := func(record *database.User) error {
		if hashed != nil {
			record.Password = *hashed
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
		return nil
	}

	if u := s.srv.getUser(username); u != nil {
		_, err := callUser(ctx, u, func(ctx context.Context, u *user) (struct{}, error) {
			err := u.updateUser(ctx, apply)
			// Force clients to re-authenticate with the new password
			if err == nil && hashed != nil {
				for _, dc := range u.downstreamConns {
					dc.Close()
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
	if err := apply(record); err != nil {
		return err
	}
	return s.srv.db.StoreUser(ctx, record)
}

func (s *adminService) DeleteUser(ctx context.Context, username string) error {
	if err := s.checkNotLastAdmin(ctx, username); err != nil {
		return err
	}
	if u := s.srv.getUser(username); u != nil {
		ctx, cancel := context.WithTimeout(ctx, adminCallTimeout)
		defer cancel()
		if err := u.stop(ctx); err != nil {
			return fmt.Errorf("failed to stop user: %w", err)
		}
	}

	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return err
	}
	if err := s.srv.db.DeleteUser(ctx, record.ID); err != nil {
		return fmt.Errorf("failed to delete user: %w", err)
	}
	s.logger().Info("user deleted via admin API", "user", username)
	return nil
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
	if u := s.srv.getUser(username); u != nil {
		return u, nil
	}
	if _, err := s.getUserRecord(ctx, username); err != nil {
		return nil, err
	}
	return nil, errUserNotLoaded
}

var errUserNotLoaded = adminapi.InvalidError("this user is not loaded by the bouncer; restart nubbed to manage its networks")

func (s *adminService) CreateNetwork(ctx context.Context, username string, p adminapi.NetworkParams) (*adminapi.Network, error) {
	if p.Addr == nil || strings.TrimSpace(*p.Addr) == "" {
		return nil, adminapi.InvalidError("network address is required")
	}

	record := database.NewNetwork(strings.TrimSpace(*p.Addr))
	applyNetworkParams(record, p)

	u, err := s.runningUser(ctx, username)
	if err != nil {
		return nil, err
	}
	net, err := callUser(ctx, u, func(ctx context.Context, u *user) (*adminapi.Network, error) {
		if record.Enabled {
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
		network, err := u.createNetwork(ctx, record, true)
		if err != nil {
			return nil, err
		}
		n := networkFromRecord(&network.Network)
		return &n, nil
	})
	if errors.Is(err, errUserNotRunning) {
		return nil, errUserNotLoaded
	}
	return net, err
}

func (s *adminService) UpdateNetwork(ctx context.Context, username string, id int64, p adminapi.NetworkParams) error {
	if p.Addr != nil && strings.TrimSpace(*p.Addr) == "" {
		return adminapi.InvalidError("network address is required")
	}

	u, err := s.runningUser(ctx, username)
	if err != nil {
		return err
	}
	_, err = callUser(ctx, u, func(ctx context.Context, u *user) (struct{}, error) {
		net := u.getNetworkByID(id)
		if net == nil {
			return struct{}{}, adminapi.ErrNotFound
		}

		record := net.Network // copy
		wasEnabled := record.Enabled
		applyNetworkParams(&record, p)
		enforceLimit := !wasEnabled

		if enforceLimit && record.Enabled {
			if err := u.canEnableNewNetwork(); err != nil {
				return struct{}{}, adminapi.InvalidError(err.Error())
			}
		}
		if err := u.checkNetwork(&record); err != nil {
			return struct{}{}, adminapi.InvalidError(err.Error())
		}
		if err := checkUpstreamInsecurePolicyChange(u.srv.Config().UpstreamInsecure, u.Admin, &net.Network, &record); err != nil {
			return struct{}{}, &adminForbiddenError{err.Error()}
		}
		_, err := u.updateNetwork(ctx, &record, enforceLimit)
		return struct{}{}, err
	})
	if errors.Is(err, errUserNotRunning) {
		return errUserNotLoaded
	}
	return err
}

func (s *adminService) DeleteNetwork(ctx context.Context, username string, id int64) error {
	u, err := s.runningUser(ctx, username)
	if err != nil {
		return err
	}
	_, err = callUser(ctx, u, func(ctx context.Context, u *user) (struct{}, error) {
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
		CreatedAt:   record.CreatedAt,
	}
}

func networkFromRecord(record *database.Network) adminapi.Network {
	return adminapi.Network{
		ID:                    record.ID,
		Name:                  record.Name,
		Addr:                  record.Addr,
		Nick:                  record.Nick,
		Username:              record.Username,
		Realname:              record.Realname,
		Pass:                  record.Pass,
		ConnectCommands:       slices.Clone(record.ConnectCommands),
		CertFP:                record.CertFP,
		TLSInsecureSkipVerify: record.TLSInsecureSkipVerify,
		AutoAway:              record.AutoAway,
		Enabled:               record.Enabled,
	}
}

func applyNetworkParams(record *database.Network, p adminapi.NetworkParams) {
	if p.Name != nil {
		record.Name = strings.TrimSpace(*p.Name)
	}
	if p.Addr != nil {
		record.Addr = strings.TrimSpace(*p.Addr)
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
		var cmds []string
		for _, cmd := range *p.ConnectCommands {
			if cmd = strings.TrimSpace(cmd); cmd != "" {
				cmds = append(cmds, cmd)
			}
		}
		record.ConnectCommands = cmds
	}
	if p.CertFP != nil {
		record.CertFP = strings.TrimSpace(*p.CertFP)
	}
	if p.TLSInsecureSkipVerify != nil {
		record.TLSInsecureSkipVerify = *p.TLSInsecureSkipVerify
	}
	if p.AutoAway != nil {
		record.AutoAway = *p.AutoAway
	}
	if p.Enabled != nil {
		record.Enabled = *p.Enabled
	}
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
func nubbeVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}

// checkNotLastAdmin refuses to demote, disable or delete username if it is
// the only enabled administrator, so the admin UI can't lock everyone out.
func (s *adminService) checkNotLastAdmin(ctx context.Context, username string) error {
	users, err := s.srv.db.ListUsers(ctx)
	if err != nil {
		return fmt.Errorf("failed to list users: %w", err)
	}
	targetIsAdmin := false
	admins := 0
	for _, u := range users {
		if !u.Admin || !u.Enabled {
			continue
		}
		admins++
		if u.Username == username {
			targetIsAdmin = true
		}
	}
	if targetIsAdmin && admins <= 1 {
		return adminapi.InvalidError("cannot demote, disable or delete the last enabled administrator")
	}
	return nil
}
