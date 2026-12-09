package webadmin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

func (s *server) handleNetworkPerformPost(w http.ResponseWriter, r *http.Request) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to edit this network.")
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return
	}

	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	action := adminapi.ConnectCommandAction(r.PostForm.Get("action"))
	edit := adminapi.ConnectCommandEdit{Action: action}
	switch action {
	case adminapi.ConnectCommandAdd:
		edit.Command = r.PostForm.Get("command")
	case adminapi.ConnectCommandRemove:
		idx, err := strconv.Atoi(r.PostForm.Get("index"))
		if err != nil {
			s.renderError(w, r, http.StatusBadRequest, "Invalid perform command index.")
			return
		}
		edit.Index = &idx
	case adminapi.ConnectCommandMove:
		idx, err := strconv.Atoi(r.PostForm.Get("index"))
		if err != nil {
			s.renderError(w, r, http.StatusBadRequest, "Invalid perform command source index.")
			return
		}
		toIdx, err := strconv.Atoi(r.PostForm.Get("to_index"))
		if err != nil {
			s.renderError(w, r, http.StatusBadRequest, "Invalid perform command destination index.")
			return
		}
		edit.Index = &idx
		edit.ToIndex = toIdx
	case adminapi.ConnectCommandClear:
	default:
		s.renderError(w, r, http.StatusBadRequest, "Unknown perform command action.")
		return
	}

	if _, err := s.svc.EditConnectCommands(r.Context(), target, id, edit); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			_, msg := mapServiceError(err)
			s.renderNetworkEditWithPerformError(w, r, target, id, msg)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}

	http.Redirect(w, r, s.url(fmt.Sprintf("/users/%s/networks/%d/edit#perform", url.PathEscape(target), id)), http.StatusSeeOther)
}

func (s *server) renderNetworkEditWithPerformError(w http.ResponseWriter, r *http.Request, target string, id int64, msg string) {
	ac := getAuthContext(r)
	ns, err := s.svc.GetNetwork(r.Context(), target, id)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	nav := "users"
	if target == ac.user.Username {
		nav = "networks"
	}
	d := networkFormData{
		basePageData:            s.newBaseData(r, "Edit network — Nubbe admin", nav),
		IsNew:                   false,
		TargetUser:              target,
		NetworkID:               ns.ID,
		Name:                    ns.Name,
		Nick:                    ns.Nick,
		Username:                ns.Username,
		Realname:                ns.Realname,
		HasPass:                 ns.HasPass,
		HasConnectCommands:      ns.HasConnectCommands,
		ConnectCommandsRedacted: ns.ConnectCommandsRedacted,
		PerformError:            msg,
		CertFP:                  ns.CertFP,
		TLSInsecureSkipVerify:   ns.TLSInsecureSkipVerify,
		Proxy:                   ns.Proxy,
		AutoAway:                ns.AutoAway,
		AwayMessage:             ns.AwayMessage,
		AwayDelay:               strconv.Itoa(ns.AwayDelay),
		AwayNick:                ns.AwayNick,
		Buffextras:              formatTriStateBool(ns.Buffextras),
		Enabled:                 ns.Enabled,
	}
	d.Conn, d.Host, d.Port = splitNetworkAddr(ns.Addr)
	d.ShowAdvanced = d.HasConnectCommands || d.CertFP != "" || d.TLSInsecureSkipVerify || d.Proxy != "" ||
		d.AwayMessage != "" || d.AwayNick != "" || ns.AwayDelay >= 0 || ns.Buffextras != nil
	s.fillNetworkFormHints(r, &d)
	s.renderPage(w, http.StatusBadRequest, "network_form", d)
}

func formatTriStateBool(p *bool) string {
	if p == nil {
		return ""
	}
	if *p {
		return "true"
	}
	return "false"
}
