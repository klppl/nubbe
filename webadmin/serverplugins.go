package webadmin

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/plugin"
)

type serverPluginField struct {
	plugin.Setting
	Value     string
	HasSecret bool
}

type serverPluginCard struct {
	adminapi.ServerPlugin
	DetailPath string
	Fields     []serverPluginField
	// HasServerUI is set when the plugin has server-wide panels or actions.
	HasServerUI bool
}

type serverPluginsPageData struct {
	basePageData
	Tab     string
	Plugins []serverPluginCard
}

func (s *server) handleServerPlugins(w http.ResponseWriter, r *http.Request) {
	plugins, err := s.svc.ListServerPlugins(r.Context())
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	d := serverPluginsPageData{
		basePageData: s.newBaseData(r, "Plugins — Nubbe admin", "server"),
		Tab:          "plugins",
	}
	if r.URL.Query().Get("saved") == "1" {
		d.Flash = "Server plugins updated."
	}
	for _, p := range plugins {
		card := serverPluginCard{ServerPlugin: p, DetailPath: "/server/plugins/" + url.PathEscape(p.Name)}
		if p.Loaded && !p.Disabled {
			if ui, err := s.svc.GetPluginUI(r.Context(), "", 0, p.Name); err == nil && ui != nil {
				card.HasServerUI = len(ui.Panels) > 0 || len(ui.Actions) > 0
			}
		}
		for _, st := range p.Settings {
			card.Fields = append(card.Fields, serverPluginField{
				Setting: st, Value: strings.Join(p.Values[st.Key], "\n"), HasSecret: p.HasSecret[st.Key],
			})
		}
		d.Plugins = append(d.Plugins, card)
	}
	s.renderPage(w, http.StatusOK, "server_plugins", d)
}

func (s *server) handleServerPluginsPost(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name, action := r.PostForm.Get("name"), r.PostForm.Get("action")
	if (action == "load" || action == "unload") && r.PostForm.Get("confirm") != "yes" {
		s.handleServiceError(w, r, adminapi.InvalidError("confirm the change before submitting"))
		return
	}
	var err error
	switch action {
	case "unload":
		err = s.svc.UnloadServerPlugin(ctx, name)
	case "load", "config":
		var cfg map[string][]string
		cfg, err = s.serverPluginForm(r, name)
		if err == nil {
			if action == "load" {
				err = s.svc.LoadServerPlugin(ctx, name, cfg)
			} else {
				err = s.svc.UpdateServerPluginConfig(ctx, name, cfg)
			}
		}
	default:
		err = adminapi.InvalidError("unknown action")
	}
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url("/server/plugins?saved=1"), http.StatusSeeOther)
}

func (s *server) serverPluginForm(r *http.Request, name string) (map[string][]string, error) {
	plugins, err := s.svc.ListServerPlugins(r.Context())
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(plugins, func(p adminapi.ServerPlugin) bool { return p.Name == name })
	if i < 0 {
		return nil, adminapi.ErrNotFound
	}
	p := plugins[i]
	if p.Source == adminapi.PluginSourceConfig {
		return nil, adminapi.ErrForbidden
	}
	if !p.Configurable {
		return nil, nil
	}
	if !p.Typed {
		cfg, err := config.ReadPluginOptions(strings.NewReader(r.PostForm.Get("raw")))
		if err != nil {
			return nil, adminapi.InvalidError("invalid plugin option syntax")
		}
		return cfg, nil
	}
	cfg := make(map[string][]string)
	for _, st := range p.Settings {
		value := r.PostForm.Get("setting." + st.Key)
		if st.Type == plugin.SettingSecret && r.PostForm.Get("clear."+st.Key) == "yes" {
			cfg[st.Key] = []string{""}
		} else if value != "" {
			cfg[st.Key] = []string{value}
		}
	}
	return cfg, nil
}
