package bouncer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

// pluginDataTimeout bounds database calls made on behalf of plugins.
const pluginDataTimeout = 10 * time.Second

// errPluginUnknownNetwork is returned when a plugin addresses a network the
// user doesn't have.
var errPluginUnknownNetwork = errors.New("unknown network")

type pluginDataKey struct {
	plugin    string
	kind      string
	networkID int64
	key       string
}

type pluginUserData struct {
	userID   int64
	networks map[string]int64 // network name -> ID
	values   map[pluginDataKey]string
}

type userWriteLock struct {
	mu      sync.Mutex
	waiters int
}

// pluginDataCache serves plugin storage and settings from memory, backed by
// the PluginData table (and server_plugin_data for server-wide plugin data
// when user == "" and network == ""). Users are loaded lazily on first access.
type pluginDataCache struct {
	db database.Database

	mu          sync.Mutex
	users       map[string]*pluginUserData
	userLocks   map[string]*userWriteLock
	serverData  map[string]map[string]string // plugin -> key -> value
	serverLocks map[string]*userWriteLock
	gen         uint64
}

func newPluginDataCache(db database.Database) *pluginDataCache {
	return &pluginDataCache{
		db:          db,
		users:       make(map[string]*pluginUserData),
		userLocks:   make(map[string]*userWriteLock),
		serverData:  make(map[string]map[string]string),
		serverLocks: make(map[string]*userWriteLock),
	}
}

func (c *pluginDataCache) lockServerWrite(pluginName string) func() {
	c.mu.Lock()
	l := c.serverLocks[pluginName]
	if l == nil {
		l = &userWriteLock{}
		c.serverLocks[pluginName] = l
	}
	l.waiters++
	c.mu.Unlock()

	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		c.mu.Lock()
		l.waiters--
		if l.waiters == 0 && c.serverLocks[pluginName] == l {
			delete(c.serverLocks, pluginName)
		}
		c.mu.Unlock()
	}
}

func (c *pluginDataCache) loadServer(pluginName string) (map[string]string, error) {
	c.mu.Lock()
	m := c.serverData[pluginName]
	c.mu.Unlock()
	if m != nil {
		return m, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), pluginDataTimeout)
	defer cancel()
	rows, err := c.db.ListServerPluginData(ctx, pluginName)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if cur := c.serverData[pluginName]; cur != nil {
		return cur, nil
	}
	c.serverData[pluginName] = rows
	return rows, nil
}

// lockUserWrite serializes DB writes and cache updates for a single user
// without blocking reads or other users' writes.
func (c *pluginDataCache) lockUserWrite(username string) func() {
	c.mu.Lock()
	l := c.userLocks[username]
	if l == nil {
		l = &userWriteLock{}
		c.userLocks[username] = l
	}
	l.waiters++
	c.mu.Unlock()

	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		c.mu.Lock()
		l.waiters--
		if l.waiters == 0 && c.userLocks[username] == l {
			delete(c.userLocks, username)
		}
		c.mu.Unlock()
	}
}

// invalidate drops cached data for username, e.g. after its networks or the
// user itself changed.
func (c *pluginDataCache) invalidate(username string) {
	c.mu.Lock()
	delete(c.users, username)
	c.gen++
	c.mu.Unlock()
}

func (c *pluginDataCache) load(username string) (*pluginUserData, error) {
	c.mu.Lock()
	d := c.users[username]
	startGen := c.gen
	c.mu.Unlock()
	if d != nil {
		return d, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), pluginDataTimeout)
	defer cancel()

	record, err := c.db.GetUser(ctx, username)
	if err != nil {
		return nil, err
	}
	nets, err := c.db.ListNetworks(ctx, record.ID)
	if err != nil {
		return nil, err
	}
	rows, err := c.db.ListPluginData(ctx, record.ID)
	if err != nil {
		return nil, err
	}

	d = &pluginUserData{
		userID:   record.ID,
		networks: make(map[string]int64, len(nets)),
		values:   make(map[pluginDataKey]string, len(rows)),
	}
	for _, n := range nets {
		d.networks[n.GetName()] = n.ID
	}
	for _, r := range rows {
		d.values[pluginDataKey{r.Plugin, r.Kind, r.NetworkID, r.Key}] = r.Value
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if cur := c.users[username]; cur != nil {
		return cur, nil
	}
	if c.gen == startGen {
		c.users[username] = d
	}
	return d, nil
}

// networkID resolves a network name; "" is the user-wide scope (0).
func (d *pluginUserData) networkID(network string) (int64, bool) {
	if network == "" {
		return 0, true
	}
	id, ok := d.networks[network]
	return id, ok
}

func (c *pluginDataCache) get(pluginName, kind, user, network, key string) (string, bool) {
	if user == "" {
		if kind != plugin.KindData || network != "" {
			return "", false
		}
		m, err := c.loadServer(pluginName)
		if err != nil {
			return "", false
		}
		c.mu.Lock()
		v, ok := m[key]
		c.mu.Unlock()
		return v, ok
	}
	d, err := c.load(user)
	if err != nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	netID, ok := d.networkID(network)
	if !ok {
		return "", false
	}
	v, ok := d.values[pluginDataKey{pluginName, kind, netID, key}]
	return v, ok
}

func (c *pluginDataCache) list(pluginName, kind, user, network, prefix string) map[string]string {
	out := make(map[string]string)
	if user == "" {
		if kind != plugin.KindData || network != "" {
			return out
		}
		m, err := c.loadServer(pluginName)
		if err != nil {
			return out
		}
		c.mu.Lock()
		for k, v := range m {
			if strings.HasPrefix(k, prefix) {
				out[k] = v
			}
		}
		c.mu.Unlock()
		return out
	}
	d, err := c.load(user)
	if err != nil {
		return out
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	netID, ok := d.networkID(network)
	if !ok {
		return out
	}
	for k, v := range d.values {
		if k.plugin == pluginName && k.kind == kind && k.networkID == netID && strings.HasPrefix(k.key, prefix) {
			out[k.key] = v
		}
	}
	return out
}

func (c *pluginDataCache) resolve(user, network string) (*pluginUserData, int64, error) {
	d, err := c.load(user)
	if err != nil {
		return nil, 0, fmt.Errorf("unknown user %q: %w", user, err)
	}
	c.mu.Lock()
	netID, ok := d.networkID(network)
	c.mu.Unlock()
	if !ok {
		// The network may have been created after we loaded the user.
		c.invalidate(user)
		if d, err = c.load(user); err != nil {
			return nil, 0, err
		}
		c.mu.Lock()
		netID, ok = d.networkID(network)
		c.mu.Unlock()
		if !ok {
			return nil, 0, fmt.Errorf("%w %q", errPluginUnknownNetwork, network)
		}
	}
	return d, netID, nil
}

func (c *pluginDataCache) set(ctx context.Context, pluginName, kind, user, network, key, value string) error {
	if user == "" {
		if kind != plugin.KindData {
			return fmt.Errorf("server-wide plugin settings are not stored via PluginData")
		}
		if network != "" {
			return fmt.Errorf("server-wide plugin data cannot specify a network")
		}
		unlock := c.lockServerWrite(pluginName)
		defer unlock()
		if _, err := c.loadServer(pluginName); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, pluginDataTimeout)
		defer cancel()
		if err := c.db.StoreServerPluginData(ctx, pluginName, key, value); err != nil {
			return err
		}
		c.mu.Lock()
		if cur := c.serverData[pluginName]; cur != nil {
			cur[key] = value
		}
		c.mu.Unlock()
		return nil
	}
	unlock := c.lockUserWrite(user)
	defer unlock()

	d, netID, err := c.resolve(user, network)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pluginDataTimeout)
	defer cancel()
	row := database.PluginData{Plugin: pluginName, NetworkID: netID, Kind: kind, Key: key, Value: value}
	if err := c.db.StorePluginData(ctx, d.userID, &row); err != nil {
		return err
	}
	c.mu.Lock()
	c.gen++
	if cur := c.users[user]; cur != nil && cur.userID == d.userID {
		cur.values[pluginDataKey{pluginName, kind, netID, key}] = value
	}
	c.mu.Unlock()
	return nil
}

func (c *pluginDataCache) delete(ctx context.Context, pluginName, kind, user, network, key string) error {
	if user == "" {
		if kind != plugin.KindData {
			return fmt.Errorf("server-wide plugin settings are not stored via PluginData")
		}
		if network != "" {
			return fmt.Errorf("server-wide plugin data cannot specify a network")
		}
		unlock := c.lockServerWrite(pluginName)
		defer unlock()
		if _, err := c.loadServer(pluginName); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, pluginDataTimeout)
		defer cancel()
		if err := c.db.DeleteServerPluginData(ctx, pluginName, key); err != nil {
			return err
		}
		c.mu.Lock()
		if cur := c.serverData[pluginName]; cur != nil {
			delete(cur, key)
		}
		c.mu.Unlock()
		return nil
	}
	unlock := c.lockUserWrite(user)
	defer unlock()

	d, netID, err := c.resolve(user, network)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pluginDataTimeout)
	defer cancel()
	row := database.PluginData{Plugin: pluginName, NetworkID: netID, Kind: kind, Key: key}
	if err := c.db.DeletePluginData(ctx, d.userID, &row); err != nil {
		return err
	}
	c.mu.Lock()
	c.gen++
	if cur := c.users[user]; cur != nil && cur.userID == d.userID {
		delete(cur.values, pluginDataKey{pluginName, kind, netID, key})
	}
	c.mu.Unlock()
	return nil
}

func (c *pluginDataCache) networks(user string) []string {
	d, err := c.load(user)
	if err != nil {
		return nil
	}
	c.mu.Lock()
	names := slices.Collect(maps.Keys(d.networks))
	c.mu.Unlock()
	slices.Sort(names)
	return names
}

// Backend implementation, see plugin.Backend.

var _ plugin.Backend = (*serverPluginHost)(nil)

func (h *serverPluginHost) PluginValue(plugin, kind, user, network, key string) (string, bool) {
	return h.srv.pluginData.get(plugin, kind, user, network, key)
}

func (h *serverPluginHost) SetPluginValue(ctx context.Context, plugin, kind, user, network, key, value string) error {
	return h.srv.pluginData.set(ctx, plugin, kind, user, network, key, value)
}

func (h *serverPluginHost) DeletePluginValue(ctx context.Context, plugin, kind, user, network, key string) error {
	return h.srv.pluginData.delete(ctx, plugin, kind, user, network, key)
}

func (h *serverPluginHost) ListPluginValues(plugin, kind, user, network, prefix string) map[string]string {
	return h.srv.pluginData.list(plugin, kind, user, network, prefix)
}

func (h *serverPluginHost) ClientCount(username, network string) int {
	u := h.srv.getUser(username)
	if u == nil {
		return 0
	}
	counts := u.pluginClientCounts.Load()
	if counts == nil {
		return 0
	}
	return (*counts)[network]
}

func (h *serverPluginHost) UpstreamNick(username, network string) (string, bool) {
	u := h.srv.getUser(username)
	if u == nil {
		return "", false
	}
	nicks := u.pluginUpstreamNicks.Load()
	if nicks == nil {
		return "", false
	}
	nick, ok := (*nicks)[network]
	return nick, ok
}

func (h *serverPluginHost) Networks(username string) []string {
	return h.srv.pluginData.networks(username)
}

func (h *serverPluginHost) Users() []string {
	h.srv.lock.Lock()
	names := slices.Collect(maps.Keys(h.srv.users))
	h.srv.lock.Unlock()
	slices.Sort(names)
	return names
}

func (h *serverPluginHost) PluginCounter(pluginName, name, help string) plugin.Counter {
	return h.srv.pluginMetrics.counter(h.srv.MetricsRegistry, pluginName, name, help)
}

// updatePluginClientCounts recomputes the per-network downstream counts
// exposed to plugins. It must be called on the user goroutine.
func (u *user) updatePluginClientCounts() {
	counts := map[string]int{"": len(u.downstreamConns)}
	for _, dc := range u.downstreamConns {
		if dc.network != nil {
			counts[dc.network.GetName()]++
		}
	}
	u.pluginClientCounts.Store(&counts)
}

// updatePluginUpstreamNicks recomputes the per-network registered upstream
// nicks exposed to plugins. It must be called on the user goroutine.
func (u *user) updatePluginUpstreamNicks() {
	nicks := make(map[string]string, len(u.networks))
	for _, n := range u.networks {
		if n.conn != nil && n.conn.registered && n.conn.nick != "" {
			nicks[n.GetName()] = n.conn.nick
		}
	}
	u.pluginUpstreamNicks.Store(&nicks)
}
