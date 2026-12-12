package bouncer

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/xirc"
)

func (s *adminService) ImportAccountConfig(ctx context.Context, username string, doc adminapi.AccountConfig, options adminapi.AccountConfigImportOptions) (_ adminapi.AccountConfigSummary, auditErr error) {
	if !options.DryRun {
		defer func() { s.recordAudit(ctx, "user.config.import", username, auditErr) }()
	}
	if doc.Version != adminapi.AccountConfigVersion {
		return adminapi.AccountConfigSummary{}, adminapi.InvalidError("unsupported account configuration version")
	}
	if doc.SecretsIncluded && !options.IncludeSecrets {
		return adminapi.AccountConfigSummary{}, adminapi.InvalidError("enable secret import to use this configuration document")
	}
	u, err := s.runningUser(ctx, username)
	if err != nil {
		return adminapi.AccountConfigSummary{}, err
	}
	return adminCall(ctx, s, u, func(ctx context.Context, u *user) (adminapi.AccountConfigSummary, error) {
		release := s.srv.pluginData.lockUserWrite(u.Username)
		defer release()
		plan, summary, err := prepareAccountConfigImport(ctx, u, doc, options.IncludeSecrets)
		if err != nil || options.DryRun {
			return summary, err
		}
		if err := s.srv.db.ImportAccountConfig(ctx, u.ID, &plan); err != nil {
			// Database errors can contain submitted data. Never return the raw error.
			return adminapi.AccountConfigSummary{}, adminapi.InvalidError("could not save account configuration; no settings were applied")
		}
		plan.Profile.Apply(&u.User)
		s.srv.pluginData.invalidate(u.Username)
		for _, entry := range plan.Networks {
			network := newNetwork(u, &entry.Network, entry.Channels)
			u.addNetwork(network)
			u.notifyBouncerNetworkState(ctx, network.ID, getNetworkAttrs(network))
		}
		summary.Applied = true
		return summary, nil
	})
}

func prepareAccountConfigImport(ctx context.Context, u *user, doc adminapi.AccountConfig, secrets bool) (database.AccountConfigImport, adminapi.AccountConfigSummary, error) {
	var plan database.AccountConfigImport
	var summary adminapi.AccountConfigSummary
	if doc.Away != nil {
		away, err := validateConfigAway(*doc.Away)
		if err != nil {
			return plan, summary, err
		}
		old := adminapi.AccountConfigAway{Message: u.AwayMessage, DelaySeconds: u.AwayDelay, Nick: u.AwayNick}
		if old != (adminapi.AccountConfigAway{}) && old != away {
			return plan, summary, adminapi.InvalidError("the account already has different away settings")
		}
		plan.Profile.AwayMessage, plan.Profile.AwayDelay, plan.Profile.AwayNick = &away.Message, &away.DelaySeconds, &away.Nick
		summary.Away = true
	}

	manager := u.srv.pluginManager()
	infos := manager.PluginInfos()
	settings, err := configImportSettings(manager, infos, "", doc.Settings, secrets)
	if err != nil {
		return plan, summary, err
	}
	if len(settings) > 0 {
		existing, err := u.srv.db.ListPluginData(ctx, u.ID)
		if err != nil {
			return plan, summary, err
		}
		for _, row := range existing {
			if row.NetworkID == 0 && row.Kind == database.PluginDataKindSetting &&
				slices.ContainsFunc(settings, func(add database.PluginData) bool { return add.Plugin == row.Plugin && add.Key == row.Key }) {
				return plan, summary, adminapi.InvalidError("an account plugin setting already exists")
			}
		}
		plan.Settings = settings
		summary.Settings = len(settings)
	}

	names := make(map[string]bool)
	addresses := make(map[[2]string]bool)
	enabled, added := 0, 0
	for _, network := range u.networks {
		addresses[[2]string{network.Addr, network.Nick}] = true
		if network.Enabled {
			enabled++
		}
	}
	for i, network := range doc.Networks {
		entry, err := configImportNetwork(u, manager, infos, network, secrets)
		if err != nil {
			return plan, summary, adminapi.InvalidError(fmt.Sprintf("network %d: %s", i+1, err))
		}
		record := entry.Network
		name, address := record.GetName(), [2]string{record.Addr, record.Nick}
		if names[name] || (record.Nick != "" && addresses[address]) {
			return plan, summary, adminapi.InvalidError(fmt.Sprintf("network %d conflicts with another network", i+1))
		}
		names[name], addresses[address] = true, true
		if record.Enabled {
			added++
		}
		plan.Networks = append(plan.Networks, entry)
		summary.Networks++
		summary.Channels += len(entry.Channels)
		summary.Settings += len(entry.Settings)
	}
	maxNetworks := u.MaxNetworks
	if maxNetworks < 0 {
		maxNetworks = u.srv.Config().MaxUserNetworks
	}
	if added > 0 && maxNetworks >= 0 && enabled+added > maxNetworks {
		return plan, summary, adminapi.InvalidError("import exceeds the maximum enabled networks")
	}
	return plan, summary, nil
}

func validateConfigAway(away adminapi.AccountConfigAway) (adminapi.AccountConfigAway, error) {
	var err error
	away.Message, err = adminapi.ValidateAwayMessage(away.Message)
	if err != nil {
		return away, err
	}
	away.Nick, err = adminapi.ValidateAwayNick(away.Nick)
	if err != nil {
		return away, err
	}
	return away, adminapi.ValidateUserAwayDelay(away.DelaySeconds)
}

func configImportNetwork(u *user, manager *plugin.Manager, infos []plugin.Info, input adminapi.AccountConfigNetwork, secrets bool) (database.ConfigImportNetwork, error) {
	var result database.ConfigImportNetwork
	if !secrets {
		proxy, err := url.Parse(input.Proxy)
		if input.Credentials != nil || err != nil || proxy.User != nil {
			return result, adminapi.InvalidError("network contains credentials; secret import is required")
		}
	}
	if strings.TrimSpace(input.Address) == "" {
		return result, adminapi.InvalidError("network address is required")
	}
	record := database.NewNetwork(input.Address)
	params := adminapi.NetworkParams{
		Name: &input.Name, Addr: &input.Address, Nick: &input.Nick, Username: &input.Username, Realname: &input.Realname,
		CertFP: &input.CertFingerprint, TLSInsecureSkipVerify: &input.TLSInsecureSkipVerify, Proxy: &input.Proxy,
		Enabled: &input.Enabled, AutoAway: &input.AutoAway, Buffextras: input.Buffextras,
		AwayMessage: &input.Away.Message, AwayDelay: &input.Away.DelaySeconds, AwayNick: &input.Away.Nick,
	}
	if input.Credentials != nil {
		params.Pass = &input.Credentials.Pass
		params.ConnectCommands = &input.Credentials.Perform
		if err := configImportSASL(record, input.Credentials.SASL); err != nil {
			return result, err
		}
	}
	if err := applyNetworkParams(record, params); err != nil {
		return result, err
	}
	if err := u.checkNetwork(record); err != nil {
		return result, adminapi.InvalidError("invalid or conflicting network address or name")
	}
	if err := checkUpstreamInsecurePolicy(u.srv.Config().UpstreamInsecure, u.Admin, record); err != nil {
		return result, adminapi.InvalidError("upstream transport is restricted by server policy")
	}
	result.Network = *record
	seen := make(map[string]bool)
	for _, item := range input.Channels {
		if item.Key != "" && !secrets {
			return result, adminapi.InvalidError("channel contains a key; secret import is required")
		}
		if strings.ContainsAny(item.Name, "\r\n\x00") || strings.ContainsAny(item.Key, "\r\n\x00") {
			return result, adminapi.InvalidError("invalid channel name or key")
		}
		if err := validateChannelName(&network{}, item.Name); err != nil {
			return result, err
		}
		name := xirc.CaseMappingASCII(item.Name)
		if seen[name] {
			return result, adminapi.InvalidError("duplicate channel name")
		}
		seen[name] = true
		if item.DetachAfterSeconds < 0 || item.DetachAfterSeconds > math.MaxInt64/int64(time.Second) {
			return result, adminapi.InvalidError("channel detach duration is out of range")
		}
		for _, filter := range []*string{&item.RelayDetached, &item.ReattachOn, &item.DetachOn} {
			if *filter == "" {
				*filter = "default"
			}
		}
		after := time.Duration(item.DetachAfterSeconds) * time.Second
		channel := database.Channel{Name: item.Name}
		p := adminapi.ChannelParams{
			Key: &item.Key, Detached: &item.Detached, RelayDetached: &item.RelayDetached,
			ReattachOn: &item.ReattachOn, DetachAfter: &after, DetachOn: &item.DetachOn,
		}
		if err := applyChannelParams(&channel, p); err != nil {
			return result, err
		}
		result.Channels = append(result.Channels, channel)
	}
	settings, err := configImportSettings(manager, infos, record.GetName(), input.Settings, secrets)
	result.Settings = settings
	return result, err
}

func configImportSASL(record *database.Network, input *adminapi.AccountConfigSASL) error {
	if input == nil {
		return nil
	}
	record.SASL.Mechanism = input.Mechanism
	switch {
	case adminapi.IsSASLPasswordMechanism(input.Mechanism):
		record.SASL.Plain.Username, record.SASL.Plain.Password = input.Username, input.Password
	case input.Mechanism == "EXTERNAL":
		cert, certErr := x509.ParseCertificate(input.Certificate)
		key, keyErr := x509.ParsePKCS8PrivateKey(input.PrivateKey)
		signer, ok := key.(crypto.Signer)
		if certErr != nil || keyErr != nil || !ok {
			return adminapi.InvalidError("invalid upstream client certificate or private key")
		}
		public, err := x509.MarshalPKIXPublicKey(signer.Public())
		if err != nil || !bytes.Equal(public, cert.RawSubjectPublicKeyInfo) {
			return adminapi.InvalidError("upstream client certificate and key do not match")
		}
		record.SASL.External.CertBlob, record.SASL.External.PrivKeyBlob = input.Certificate, input.PrivateKey
	default:
		return adminapi.InvalidError("unsupported upstream SASL mechanism")
	}
	return nil
}

func configImportSettings(manager *plugin.Manager, infos []plugin.Info, network string, input []adminapi.AccountConfigSetting, secrets bool) ([]database.PluginData, error) {
	seen := make(map[[2]string]bool)
	var result []database.PluginData
	for _, setting := range input {
		if setting.Plugin == "" || setting.Key == "" ||
			strings.ContainsFunc(setting.Plugin, unicode.IsControl) || strings.ContainsFunc(setting.Key, unicode.IsControl) {
			return nil, adminapi.InvalidError("invalid or duplicate plugin setting")
		}
		if !secrets && configSettingMayBeSecret(infos, setting.Plugin, setting.Key) {
			return nil, adminapi.InvalidError("secret import is required for secret or unclassified plugin settings")
		}
		info := slices.IndexFunc(infos, func(info plugin.Info) bool { return info.Name == setting.Plugin })
		if info >= 0 && infos[info].ServerOnly {
			return nil, adminapi.InvalidError("server plugin cannot have account settings")
		}
		if setting.Key == plugin.EnabledKey {
			if setting.Value != "true" && setting.Value != "false" {
				return nil, adminapi.InvalidError("invalid plugin enabled setting")
			}
		} else if info >= 0 {
			decl := slices.IndexFunc(infos[info].Settings, func(st plugin.Setting) bool { return st.MatchesKey(setting.Key) })
			if decl >= 0 {
				scope := plugin.ScopeUser
				if network != "" {
					scope = plugin.ScopeNetwork
				}
				if infos[info].Settings[decl].Scope != scope {
					return nil, adminapi.InvalidError("invalid plugin setting scope")
				}
				_, normalized, err := manager.ValidateSetting(setting.Plugin, network, setting.Key, setting.Value)
				if err != nil {
					return nil, adminapi.InvalidError("invalid plugin setting value")
				}
				setting.Value = normalized
				setting.Key = infos[info].Settings[decl].StorageKey()
			}
		}
		key := [2]string{setting.Plugin, setting.Key}
		if seen[key] {
			return nil, adminapi.InvalidError("invalid or duplicate plugin setting")
		}
		seen[key] = true
		result = append(result, database.PluginData{Plugin: setting.Plugin, Key: setting.Key, Value: setting.Value})
	}
	return result, nil
}
