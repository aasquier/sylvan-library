package main

import (
	"io"
	"log/slog"
	"reflect"
	"testing"

	"github.com/aasquier/sylvan-library/go/internal/auth"
	"github.com/aasquier/sylvan-library/go/internal/config"
	"github.com/aasquier/sylvan-library/go/internal/night"
	"github.com/aasquier/sylvan-library/go/internal/sim/tier3"
)

// The door is handed every setting the configuration carries for it.
//
// The composition root used to be a literal, and a literal cannot be audited
// by anything but a reader: it named fourteen of the door's fields and not
// `Mail` or `ClientIPHeader`, both read from the environment at startup,
// both printed in the boot summary, both handed to nothing. The first meant
// the deployed instance's API chose the console mail fallback -- auth read
// as *off* through the zero `MailSettings` -- and wrote every invite and
// reset link into the platform log for three and a half months while
// reporting each a success. The second meant the rate limiter keyed every
// visitor behind the host's proxy on the proxy's own address.
//
// So this walks the two structs by name rather than listing fields: every
// field of [door.Config] that shares a name and a type with a field of
// [config.Config] must carry its value, and the composed settings
// (`Mail`) must equal what their own constructor builds from the same
// configuration. A setting added to both structs tomorrow is wired or this
// says which one is not -- a list copied by machine, never by hand.
func TestTheDoorIsHandedEverySettingTheConfigurationCarries(t *testing.T) {
	t.Parallel()
	cfg := config.Config{
		DataDir: t.TempDir(), DecksDir: t.TempDir(),
		RequireAuth: true, SecureCookies: true,
		AdminEmail: "keeper@example.test", AdminUsername: "keeper",
		BaseURL:   "https://example.test",
		EmailFrom: "sylvan-library <no-reply@example.test>",
		// A deployment's two most consequential strings, both of which the
		// old literal dropped on the floor.
		ClientIPHeader: "Fly-Client-IP",
		ResendAPIKey:   "re_test_not_a_real_key",
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	got := doorConfigFor(cfg, tier3.Settings{}, night.Settings{}, "web_dist", "assets/tarot", log)

	// Every field the two structs share by name and type.
	cv, dv := reflect.ValueOf(cfg), reflect.ValueOf(got)
	shared := 0
	for i := range cv.NumField() {
		f := cv.Type().Field(i)
		d, ok := dv.Type().FieldByName(f.Name)
		if !ok || d.Type != f.Type {
			continue
		}
		shared++
		if want, have := cv.Field(i).Interface(), dv.FieldByName(f.Name).Interface(); want != have {
			t.Errorf("door.Config.%s = %v, configuration says %v", f.Name, have, want)
		}
	}
	// The walk has to have walked something, or a rename on one side turns
	// this into a test of nothing. Seven on 2026-12-06: RequireAuth,
	// SecureCookies, DataDir, DecksDir, AdminEmail, BaseURL, ClientIPHeader.
	if shared < 7 {
		t.Errorf("only %d fields are shared by name between config.Config and door.Config; "+
			"the walk is not reading what it used to", shared)
	}

	// The composed settings: the ones with their own constructor.
	if want := auth.MailSettingsFrom(cfg); got.Mail != want {
		t.Errorf("door.Config.Mail = %+v, the configuration's mail settings are %+v", got.Mail, want)
	}
	if !got.Mail.RequireAuth {
		t.Error("an auth-on deployment's mail settings read auth as off, which is the " +
			"reading that chose the console fallback on the deployed instance")
	}
	if got.Mail.ResendAPIKey == "" {
		t.Error("the mail key did not reach the door")
	}

	// And the ones derived rather than copied.
	if got.AppDB != cfg.AppDBPath() || got.PoolPath != cfg.DBPath() || got.ScryfallDir != cfg.ScryfallDir() {
		t.Errorf("a derived path differs: app.db %q pool %q scryfall %q", got.AppDB, got.PoolPath, got.ScryfallDir)
	}
	if got.WebDist != "web_dist" || got.TarotDir != "assets/tarot" || got.Logger != log {
		t.Error("a positional argument did not land where it was aimed")
	}
	if got.Pool != nil {
		got.Pool.Close()
	}
}
