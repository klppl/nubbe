package bouncer

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

func (s *adminService) ExportAccountConfig(ctx context.Context, username string, secrets bool) (adminapi.AccountConfig, error) {
	user, err := s.getUserRecord(ctx, username)
	if err != nil {
		return adminapi.AccountConfig{}, err
	}
	networks, err := s.srv.db.ListNetworks(ctx, user.ID)
	if err != nil {
		return adminapi.AccountConfig{}, err
	}
	settings, err := s.srv.db.ListPluginData(ctx, user.ID)
	if err != nil {
		return adminapi.AccountConfig{}, err
	}
	infos := s.srv.pluginManager().PluginInfos()
	scoped := make(map[int64][]adminapi.AccountConfigSetting)
	for _, row := range settings {
		if row.Kind != database.PluginDataKindSetting || (!secrets && configSettingMayBeSecret(infos, row.Plugin, row.Key)) ||
			(row.Key == plugin.EnabledKey && row.Value != "true" && row.Value != "false") {
			continue
		}
		scoped[row.NetworkID] = append(scoped[row.NetworkID], adminapi.AccountConfigSetting{Plugin: row.Plugin, Key: row.Key, Value: row.Value})
	}
	for _, rows := range scoped {
		slices.SortFunc(rows, func(a, b adminapi.AccountConfigSetting) int {
			if n := strings.Compare(a.Plugin, b.Plugin); n != 0 {
				return n
			}
			return strings.Compare(a.Key, b.Key)
		})
	}

	out := adminapi.AccountConfig{
		Version:         adminapi.AccountConfigVersion,
		SecretsIncluded: secrets,
		Networks:        make([]adminapi.AccountConfigNetwork, 0, len(networks)),
		Settings:        scoped[0],
	}
	away := adminapi.AccountConfigAway{Message: user.AwayMessage, DelaySeconds: user.AwayDelay, Nick: user.AwayNick}
	if away != (adminapi.AccountConfigAway{}) {
		out.Away = &away
	}
	for _, network := range networks {
		channels, err := s.srv.db.ListChannels(ctx, network.ID)
		if err != nil {
			return adminapi.AccountConfig{}, err
		}
		exported := configExportNetwork(network, channels, secrets)
		exported.Settings = scoped[network.ID]
		out.Networks = append(out.Networks, exported)
	}
	if secrets {
		s.recordAudit(ctx, "credentials.config.export", username, nil)
	}
	return out, nil
}

func configSettingMayBeSecret(infos []plugin.Info, name, key string) bool {
	if key == plugin.EnabledKey {
		return false
	}
	for _, info := range infos {
		if info.Name != name {
			continue
		}
		for _, declaration := range info.Settings {
			if declaration.MatchesKey(key) {
				return declaration.Type == plugin.SettingSecret
			}
		}
	}
	return true
}

func configExportNetwork(n database.Network, channels []database.Channel, secrets bool) adminapi.AccountConfigNetwork {
	out := adminapi.AccountConfigNetwork{
		Name: n.Name, Address: n.Addr, Nick: n.Nick, Username: n.Username, Realname: n.Realname,
		CertFingerprint: n.CertFP, TLSInsecureSkipVerify: n.TLSInsecureSkipVerify, Proxy: n.Proxy,
		Enabled: n.Enabled, AutoAway: n.AutoAway, Buffextras: n.Buffextras,
		Away: adminapi.AccountConfigAway{Message: n.AwayMessage, DelaySeconds: n.AwayDelay, Nick: n.AwayNick},
	}
	if secrets {
		if n.Pass != "" || len(n.ConnectCommands) > 0 || n.SASL.Mechanism != "" {
			out.Credentials = &adminapi.AccountConfigCredentials{Pass: n.Pass, Perform: n.ConnectCommands}
			if n.SASL.Mechanism != "" {
				out.Credentials.SASL = &adminapi.AccountConfigSASL{
					Mechanism: n.SASL.Mechanism, Username: n.SASL.Plain.Username, Password: n.SASL.Plain.Password,
					Certificate: n.SASL.External.CertBlob, PrivateKey: n.SASL.External.PrivKeyBlob,
				}
			}
		}
	} else {
		out.Address = configURLWithoutSecrets(n.Addr)
		out.Proxy = configURLWithoutSecrets(n.Proxy)
	}
	for _, channel := range channels {
		ch := adminapi.AccountConfigChannel{
			Name: channel.Name, Detached: channel.Detached, RelayDetached: filterString(channel.RelayDetached),
			ReattachOn: filterString(channel.ReattachOn), DetachAfterSeconds: int64(channel.DetachAfter / time.Second),
			DetachOn: filterString(channel.DetachOn),
		}
		if secrets {
			ch.Key = channel.Key
		}
		out.Channels = append(out.Channels, ch)
	}
	return out
}

func configURLWithoutSecrets(raw string) string {
	if !strings.Contains(raw, "://") {
		if strings.ContainsAny(raw, "@?#") {
			return ""
		}
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}
