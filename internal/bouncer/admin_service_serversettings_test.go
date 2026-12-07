package bouncer

import (
	"errors"
	"testing"

	"github.com/klppl/nubbe/adminapi"
)

func TestAdminServiceServerSettingsReload(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := t.Context()
	cfg := *srv.Config()
	cfg.Title, cfg.MOTD, cfg.MaxUserNetworks = "file title", "file motd", 3
	if err := srv.SetFileConfig(ctx, &cfg); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateServerSetting(ctx, "title", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateServerSetting(ctx, "motd", "first\r\nsecond"); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateServerSetting(ctx, "max-user-networks", "-2"); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid limit = %v", err)
	}
	if err := svc.UpdateServerSetting(ctx, "max-user-networks", " 4 "); err != nil {
		t.Fatal(err)
	}
	changed := *srv.Config()
	if changed.Title != "" || changed.MOTD != "first\nsecond" || changed.MaxUserNetworks != 4 ||
		cfg.Title != "file title" || cfg.MOTD != "file motd" || cfg.MaxUserNetworks != 3 {
		t.Fatalf("effective config or original config incorrect: %+v, %+v", changed, cfg)
	}
	cfg.Title, cfg.MOTD, cfg.MaxUserNetworks = "reloaded title", "reloaded motd", 5
	if err := srv.SetFileConfig(ctx, &cfg); err != nil {
		t.Fatal(err)
	}
	settings, err := svc.GetServerSettings(ctx)
	if err != nil || settings[0].Source != "override" || settings[0].Value != "" || settings[1].Value != "first\nsecond" || settings[2].Value != "4" {
		t.Fatalf("overrides were lost on reload: %+v, %v", settings, err)
	}
	if err := svc.ResetServerSetting(ctx, "title"); err != nil {
		t.Fatal(err)
	}
	if srv.Config().Title != "reloaded title" || srv.Config().MaxUserNetworks != 4 {
		t.Fatalf("reset did not recover file value: %+v", srv.Config())
	}
	if err := svc.UpdateServerSetting(ctx, "db", "other"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("file-only setting edit = %v", err)
	}
}
