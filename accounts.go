package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gitlab.com/koushamad/tuikit/account"
	"gitlab.com/koushamad/tuikit/auth"
)

// Accounts are tuikit's, shared with the other tools: sign in once in any
// of them. caltui holds several at once, as Apple Calendar does; each
// calendar in the cache knows its account by its ID.

const (
	kindICloud = account.ICloud
	kindGoogle = account.Google
)

type Account = account.Account

func kindName(kind string) string { return account.KindName(kind) }

func (c Config) accountLabel(id string) string { return account.List(c.Accounts).Label(id) }

func (c Config) account(id string) (Account, bool) { return account.List(c.Accounts).Get(id) }

func (c Config) findAccount(ref string) (Account, error) {
	a, err := account.List(c.Accounts).Find(ref)
	if err != nil {
		return a, fmt.Errorf("%v; caltui accounts lists them", err)
	}
	return a, nil
}

func signedIn(cfg Config) bool { return len(cfg.Accounts) > 0 }

// accountClient is a CalDAV client signed in to one account.
func accountClient(cfg Config, a Account) (*Client, error) {
	switch a.Kind {
	case kindICloud:
		pw, _, err := auth.Password(a.User)
		if err != nil {
			return nil, fmt.Errorf("%v: caltui login icloud", err)
		}
		return NewClient(iCloudURL, a.User, pw), nil
	case kindGoogle:
		return googleClient(a)
	}
	return nil, errors.New("unknown kind of account " + a.Kind)
}

// adoptOldAccounts moves the accounts caltui kept on its own (before the
// shared sign-in) into tuikit's list and keychain, once: the account lines
// of caltui's config, its keychain entries, its password file and
// password_command. CALTUI_PASSWORD keeps working as TUI_PASSWORD.
func adoptOldAccounts(cfg *Config) {
	if v := os.Getenv("CALTUI_PASSWORD"); v != "" && os.Getenv("TUI_PASSWORD") == "" {
		os.Setenv("TUI_PASSWORD", v)
	}
	if len(cfg.oldAccounts) == 0 && cfg.oldPasswordCommand == "" {
		return
	}
	for _, a := range cfg.oldAccounts {
		var scopes []string
		if a.Kind == kindGoogle {
			scopes = []string{auth.ScopeCalendar}
		}
		if err := auth.Adopt("caltui", a, scopes); err != nil {
			fmt.Fprintln(os.Stderr, "caltui: moving", a.User, "to the shared sign-in:", err)
			return // tried again next time
		}
	}
	if cfg.oldPasswordCommand != "" {
		_ = account.SetPasswordCommand(cfg.oldPasswordCommand)
	}
	old := filepath.Join(configDir(), "password")
	if _, err := os.Stat(old); err == nil {
		_ = os.Rename(old, filepath.Join(account.Dir(), "password"))
	}
	for _, a := range cfg.oldAccounts {
		key := a.Kind
		if strings.EqualFold(a.User, cfg.Account) {
			_ = removeConfigLine("account", a.User)
		}
		_ = removeConfigLine(key, a.User)
	}
	_ = removeConfigLine("password_command", cfg.oldPasswordCommand)
	cfg.oldAccounts, cfg.oldPasswordCommand = nil, ""
}
