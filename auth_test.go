package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func isolateConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("CALTUI_PASSWORD", "")
	keyring.MockInit()
}

func runLogin(t *testing.T, f *fakeICloud, input, pass string, keychain bool) (string, error) {
	t.Helper()
	cfg, _ := loadConfig()
	var out strings.Builder
	err := login(context.Background(), loginIO{
		in: bufio.NewReader(strings.NewReader(input)), out: &out,
		secret: func(func() (string, bool)) (string, error) { return pass, nil },
		server: f.front.URL, keychain: keychain,
	}, cfg, kindICloud)
	return out.String(), err
}

func TestLoginKeychain(t *testing.T) {
	isolateConfig(t)
	f := newFakeICloud(t)
	if _, err := runLogin(t, f, f.user+"\ny\ny\ny\n", "wrong", true); !errors.Is(err, ErrAuth) {
		t.Fatalf("a wrong password must fail: %v", err)
	}
	if _, err := os.Stat(configPath()); err == nil {
		t.Fatal("a failed login must not write the config")
	}
	out, err := runLogin(t, f, f.user+"\n", f.pass, true)
	if err != nil || !strings.Contains(out, "2 calendars") || !strings.Contains(out, "keychain") {
		t.Fatalf("login: %v\n%s", err, out)
	}
	if strings.Contains(out, f.pass) {
		t.Fatal("the password was printed")
	}
	cfg, _ := loadConfig()
	pw, src, err := password(cfg)
	if err != nil || pw != f.pass || src != "keychain" || cfg.Account != f.user {
		t.Fatalf("password: found %v from %s, %v, account %q", pw != "", src, err, cfg.Account)
	}
	// The Apple ID is offered again: just Enter keeps it.
	if _, err := runLogin(t, f, "\n", f.pass, true); err != nil {
		t.Fatalf("login again: %v", err)
	}

	var out2 strings.Builder
	if err := logout(&out2, cfg, ""); err != nil {
		t.Fatal(err)
	}
	cfg, _ = loadConfig()
	if _, _, err := password(cfg); !errors.Is(err, errNoPassword) {
		t.Fatalf("after logout: %v", err)
	}
}

func TestLoginWithoutKeychain(t *testing.T) {
	isolateConfig(t)
	f := newFakeICloud(t)
	if _, err := runLogin(t, f, f.user+"\nn\n", f.pass, false); err == nil {
		t.Fatal("declining the file must not log in")
	}
	if _, err := runLogin(t, f, f.user+"\ny\n", f.pass, false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(passwordFile())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the password file: %v %v", fi, err)
	}
	cfg, _ := loadConfig()
	if pw, src, err := password(cfg); err != nil || pw != f.pass || src != "file" {
		t.Fatalf("from the file: %v %s", err, src)
	}
	// Readable by others: refused.
	os.Chmod(passwordFile(), 0o644)
	if _, _, err := password(cfg); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("an open password file must be refused: %v", err)
	}
}

func TestPasswordSourcesInOrder(t *testing.T) {
	isolateConfig(t)
	cfg := defaultConfig()
	cfg.Account = "a@example.com"
	keyring.Set(keyringService, cfg.Account, "from-keychain")
	t.Setenv("CALTUI_PASSWORD", "from-env")
	if pw, src, _ := password(cfg); pw != "from-env" || src != "CALTUI_PASSWORD" {
		t.Fatalf("the environment comes before the keychain: %s", src)
	}
	cfg.PasswordCommand = "printf 'from-command\\n'"
	if pw, src, _ := password(cfg); pw != "from-command" || src != "password_command" {
		t.Fatalf("password_command comes first: %q %s", pw, src)
	}
	cfg.PasswordCommand = "exit 3"
	if _, _, err := password(cfg); err == nil {
		t.Fatal("a failing password_command must be an error, not a fallback")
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

func TestCleanPassword(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[200~abcd-efgh-ijkl-mnop\x1b[201~": "abcd-efgh-ijkl-mnop",
		" abcd-efgh-ijkl-mnop\r\n":              "abcd-efgh-ijkl-mnop",
	} {
		if got := cleanPassword(in); got != want || !appPasswordRe.MatchString(got) {
			t.Errorf("%q: %q", in, got)
		}
	}
	if s := passwordShape("Secret123!"); s != "10 characters, with uppercase and digits and symbols other than -" {
		t.Errorf("shape: %s", s)
	}
}

func TestEditSecret(t *testing.T) {
	for in, want := range map[string]string{
		"abcd-efgh-ijkl-mnop\r":                   "abcd-efgh-ijkl-mnop",
		"\x1b[200~abcd-efgh-ijkl-mnop\x1b[201~\r": "abcd-efgh-ijkl-mnop",
		"abcx\x7fd-efgh-ijkl-mnop\n":              "abcd-efgh-ijkl-mnop",
		"wrong\x15abcd-efgh-ijkl-mnop\r":          "abcd-efgh-ijkl-mnop",
		"abcd\x1b[D-efgh-ijkl-mnop\r":             "abcd-efgh-ijkl-mnop",
		"abcd-efgh-ijkl-mnop":                     "abcd-efgh-ijkl-mnop", // no Enter, input ends
		"pässwörd\x7f\r":                          "pässwör",
	} {
		var out strings.Builder
		got, err := editSecret(strings.NewReader(in), &out, nil)
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
		if strings.Contains(out.String(), "abcd") || strings.Contains(out.String(), "pä") {
			t.Errorf("%q: the password was echoed: %q", in, out.String())
		}
	}
	var out strings.Builder
	got, _ := editSecret(strings.NewReader("ab\r"), &out, nil)
	if got != "ab" || out.String() != "••\r\n" {
		t.Errorf("marks: %q", out.String())
	}
	if _, err := editSecret(strings.NewReader("ab\x03"), &out, nil); err == nil {
		t.Error("ctrl-c must cancel")
	}
}

func TestLoginGuided(t *testing.T) {
	isolateConfig(t)
	f := newFakeICloud(t)
	cfg, _ := loadConfig()
	var out strings.Builder
	opened := ""
	// The clipboard holds text that is no password, then an old password
	// iCloud refuses (taken once, never again), then the new one.
	reads := 0
	err := login(context.Background(), loginIO{
		in: bufio.NewReader(strings.NewReader(f.user + "\n")), out: &out, server: f.front.URL, keychain: true,
		open: func(u string) bool { opened = u; return true },
		clipboard: func() (string, bool) {
			reads++
			switch {
			case reads == 1:
				return "some text\n", true
			case reads < 4:
				return "zzzz-zzzz-zzzz-zzzz\n", true
			}
			return f.pass + "\n", true
		},
		secret: func(watch func() (string, bool)) (string, error) {
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if pw, ok := watch(); ok {
					return pw, nil
				}
			}
			return "", errors.New("the clipboard was never taken")
		},
	}, cfg, kindICloud)
	if err != nil {
		t.Fatalf("guided login: %v\n%s", err, out.String())
	}
	if opened != appleSecurityPage || !strings.Contains(out.String(), "iCloud refused it") ||
		!strings.Contains(out.String(), "Logged in as "+f.user) || strings.Contains(out.String(), f.pass) {
		t.Fatalf("opened %q:\n%s", opened, out.String())
	}
}

func TestLoginRefusesToSendANormalPassword(t *testing.T) {
	isolateConfig(t)
	f := newFakeICloud(t)
	out, err := runLogin(t, f, f.user+"\nn\nn\nn\n", "MyApple1D", true)
	if err == nil || strings.Contains(out, "Checking with iCloud") || !strings.Contains(out, "lock your Apple ID") {
		t.Fatalf("a normal password must not be sent without a yes: %v\n%s", err, out)
	}
}
