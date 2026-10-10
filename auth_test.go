package main

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
	"gitlab.com/koushamad/tuikit/account"
	"gitlab.com/koushamad/tuikit/auth"
)

// Signing in itself is tested in tuikit; here, caltui's part of it.

func isolateConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("CALTUI_PASSWORD", "")
	t.Setenv("TUI_PASSWORD", "")
	keyring.MockInit()
}

// signIn adds an account to the shared list, as a sign-in would.
func signIn(t *testing.T, kind, user string) {
	t.Helper()
	if err := account.Add(account.Account{Kind: kind, User: user}); err != nil {
		t.Fatal(err)
	}
}

func testIO(input, pass string) (auth.IO, *strings.Builder) {
	var out strings.Builder
	return auth.IO{In: bufio.NewReader(strings.NewReader(input)), Out: &out, Keychain: true,
		Secret: func(func() (string, bool)) (string, error) { return pass, nil }}, &out
}

func TestLoginICloudThroughTuikit(t *testing.T) {
	isolateConfig(t)
	f := newFakeICloud(t)
	old := auth.ICloudCalDAV
	auth.ICloudCalDAV = f.front.URL
	t.Cleanup(func() { auth.ICloudCalDAV = old })
	lio, out := testIO("2\n", "")
	if err := login(context.Background(), lio, Config{}, ""); err == nil {
		t.Fatal("choosing Google without a Google client must fail")
	}
	lio, out = testIO("1\n"+f.user+"\n", f.pass)
	if err := login(context.Background(), lio, Config{}, ""); err != nil {
		t.Fatalf("login: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "caltui needs an app-specific password") {
		t.Fatalf("the tool should name itself:\n%s", out.String())
	}
	cfg, _ := loadConfig()
	if len(cfg.Accounts) != 1 || cfg.Accounts[0].ID() != "icloud:"+f.user {
		t.Fatalf("accounts: %+v", cfg.Accounts)
	}
	var lo strings.Builder
	if err := logout(&lo, cfg, ""); err != nil || !strings.Contains(lo.String(), "other tools") {
		t.Fatalf("logout: %v %s", err, lo.String())
	}
	if cfg, _ := loadConfig(); len(cfg.Accounts) != 0 {
		t.Fatal("signed out")
	}
}

func TestOldCaltuiAccountsMoveOver(t *testing.T) {
	isolateConfig(t)
	os.MkdirAll(configDir(), 0o700)
	os.WriteFile(configPath(), []byte("account = me@icloud.com\ngoogle = me@gmail.com\nweek_start = sunday\n"), 0o600)
	os.WriteFile(filepath.Join(configDir(), "password"), []byte("abcd-efgh-ijkl-mnop\n"), 0o600)
	keyring.Set("caltui", "google:me@gmail.com", "refresh-old")
	cfg, err := loadConfig()
	if err != nil || len(cfg.Accounts) != 2 || cfg.WeekStart != 0 {
		t.Fatalf("%+v %v", cfg, err)
	}
	if pw, src, err := auth.Password("me@icloud.com"); err != nil || pw != "abcd-efgh-ijkl-mnop" || src != "file" {
		t.Fatalf("the password file moved: %v %s", err, src)
	}
	if s := auth.GoogleScopes("me@gmail.com"); len(s) == 0 {
		t.Fatal("the Google sign-in moved, with the calendar permission")
	}
	data, _ := os.ReadFile(configPath())
	if strings.Contains(string(data), "account") || strings.Contains(string(data), "google") || !strings.Contains(string(data), "week_start") {
		t.Fatalf("the old lines leave caltui's config, the rest stays:\n%s", data)
	}
	// Again: nothing changes, nothing is lost.
	if cfg, _ := loadConfig(); len(cfg.Accounts) != 2 {
		t.Fatalf("a second load: %+v", cfg.Accounts)
	}
}

func TestConfigFile(t *testing.T) {
	isolateConfig(t)
	os.MkdirAll(configDir(), 0o700)
	os.WriteFile(configPath(), []byte("# my settings\nweek_start = sunday\ndefault_alert = 15m\n"), 0o600)
	cfg, err := loadConfig()
	if err != nil || cfg.WeekStart != 0 || cfg.DefaultAlert != 15 || cfg.DayStart != 8 {
		t.Fatalf("%+v %v", cfg, err)
	}
	if err := setConfigValue("week_start", "monday"); err != nil {
		t.Fatal(err)
	}
	if err := setConfigValue("default_calendar", "Work"); err != nil {
		t.Fatal(err)
	}
	if err := setConfigValue("default_alert", ""); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(configPath())
	if want := "# my settings\nweek_start = monday\ndefault_calendar = Work\n"; string(data) != want {
		t.Fatalf("edited in place:\n%s", data)
	}
	if err := setConfigValue("week_start", "friday"); err == nil {
		t.Fatal("a wrong value must be refused")
	}
	if err := setConfigValue("colour", "on"); err == nil {
		t.Fatal("an unknown key must be refused")
	}
	os.WriteFile(configPath(), []byte("day_start = 30\n"), 0o600)
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("a bad file should say where: %v", err)
	}
}
