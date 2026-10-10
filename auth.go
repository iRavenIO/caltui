package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/zalando/go-keyring"
	"gitlab.com/koushamad/tuikit/dav"
	"gitlab.com/koushamad/tuikit/fsx"
)

// The app-specific password, from wherever this system can keep it. In
// order: password_command from the config, $CALTUI_PASSWORD, the system
// keychain (macOS Keychain, Secret Service on Linux), and a file only the
// user can read. caltui never prints or logs it.

const keyringService = "caltui"

var errNoPassword = errors.New("not logged in: run caltui login")

func passwordFile() string { return filepath.Join(configDir(), "password") }

// password finds the first iCloud account's password.
func password(cfg Config) (pw, source string, err error) { return passwordFor(cfg, cfg.Account) }

// passwordFor finds an iCloud account's password and says where it came
// from. password_command, CALTUI_PASSWORD and the password file belong to
// the first account (the "account" line); every account has its own
// keychain entry.
func passwordFor(cfg Config, user string) (pw, source string, err error) {
	first := cfg.Account == "" || strings.EqualFold(user, cfg.Account)
	if user != "" && !first {
		if pw, err := keyring.Get(keyringService, user); err == nil && pw != "" {
			return pw, "keychain", nil
		}
		return "", "", fmt.Errorf("no password for %s: run caltui login icloud", user)
	}
	if cfg.PasswordCommand != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "-c", cfg.PasswordCommand)
		cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr // it may ask, e.g. for a GPG passphrase
		out, err := cmd.Output()
		if err != nil {
			return "", "", fmt.Errorf("password_command failed: %v", err)
		}
		if pw := strings.TrimRight(string(out), "\r\n"); pw != "" {
			return pw, "password_command", nil
		}
		return "", "", errors.New("password_command printed nothing")
	}
	if pw := os.Getenv("CALTUI_PASSWORD"); pw != "" {
		return pw, "CALTUI_PASSWORD", nil
	}
	if user == "" {
		return "", "", errNoPassword
	}
	if pw, err := keyring.Get(keyringService, user); err == nil && pw != "" {
		return pw, "keychain", nil
	}
	fi, err := os.Stat(passwordFile())
	if errors.Is(err, os.ErrNotExist) {
		return "", "", errNoPassword
	}
	if err != nil {
		return "", "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", "", fmt.Errorf("%s can be read by others; make it private with: chmod 600 %s", passwordFile(), passwordFile())
	}
	data, err := os.ReadFile(passwordFile())
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(string(data)), "file", nil
}

// appleSecurityPage is where app-specific passwords are made.
const appleSecurityPage = "https://account.apple.com/account/manage/section/security"

// loginIO is what login talks through, so tests can drive it.
type loginIO struct {
	in        *bufio.Reader
	out       io.Writer
	secret    func(watch func() (string, bool)) (string, error) // reads the password, watching the clipboard
	clipboard func() (string, bool)                             // nil: no clipboard to watch
	open      func(url string) bool                             // opens a page in the browser
	server    string
	keychain  bool // false: there is no keychain to use (tests)
}

// login walks the user through signing in: the Apple ID, then Apple's page
// in the browser to make an app-specific password, which is taken from the
// clipboard as soon as it is copied (or typed or pasted). It is checked
// with iCloud before it is kept.
// login adds an account: kind is "icloud", "google", or "" to ask.
func login(ctx context.Context, lio loginIO, cfg Config, kind string) error {
	if kind == "" {
		fmt.Fprintln(lio.out, "Which account?  1  iCloud   2  Google")
		fmt.Fprint(lio.out, "> ")
		ans, _ := lio.in.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(ans)) {
		case "1", "icloud", "i", "apple":
			kind = kindICloud
		case "2", "google", "g", "gmail":
			kind = kindGoogle
		default:
			return errors.New("not signed in: choose 1 (iCloud) or 2 (Google)")
		}
		fmt.Fprintln(lio.out)
	}
	switch kind {
	case kindGoogle:
		return loginGoogle(ctx, lio, cfg)
	case kindICloud:
		return loginICloud(ctx, lio, cfg)
	}
	return fmt.Errorf("caltui signs in to icloud or google, not %q", kind)
}

func loginGoogle(ctx context.Context, lio loginIO, cfg Config) error {
	fmt.Fprintln(lio.out, "Sign in to Google")
	fmt.Fprintln(lio.out)
	user, refresh, err := googleSignIn(ctx, lio)
	if err != nil {
		return err
	}
	where, err := keepGoogleToken(lio, user, refresh)
	if err != nil {
		return err
	}
	if err := addConfigLine(kindGoogle, user); err != nil {
		return err
	}
	c, err := googleClient(Account{Kind: kindGoogle, User: user})
	if err != nil {
		return err
	}
	cals, err := googleCalendars(ctx, c)
	if err != nil {
		return fmt.Errorf("signed in as %s, but the calendars could not be read: %v", user, err)
	}
	fmt.Fprintf(lio.out, "\nSigned in to Google as %s with %d calendars. The sign-in is in %s.\n", user, len(cals), where)
	return nil
}

func loginICloud(ctx context.Context, lio loginIO, cfg Config) error {
	fmt.Fprintln(lio.out, "Sign in to iCloud")
	fmt.Fprintln(lio.out)
	prompt := "1. Your Apple ID (the email you sign in to iCloud with): "
	if cfg.Account != "" {
		prompt = "1. Your Apple ID [" + cfg.Account + "]: "
	}
	fmt.Fprint(lio.out, prompt)
	line, err := lio.in.ReadString('\n')
	if err != nil && line == "" {
		return errors.New("no Apple ID given")
	}
	account := strings.TrimSpace(line)
	if account == "" {
		account = cfg.Account
	}
	if account == "" {
		return errors.New("no Apple ID given")
	}

	fmt.Fprintln(lio.out)
	fmt.Fprintln(lio.out, "2. caltui needs an app-specific password from Apple (your normal password")
	fmt.Fprintln(lio.out, "   does not work for calendar apps).")
	if lio.open != nil && lio.open(appleSecurityPage) {
		fmt.Fprintln(lio.out, "   Apple's account page is opening in your browser. There:")
	} else {
		fmt.Fprintln(lio.out, "   Open "+appleSecurityPage+" and there:")
	}
	fmt.Fprintln(lio.out, "     - sign in with your Apple ID")
	fmt.Fprintln(lio.out, "     - choose App-Specific Passwords, then +")
	fmt.Fprintln(lio.out, "     - give it a name (caltui) and copy the password Apple shows")
	fmt.Fprintln(lio.out)

	var rejected []string // passwords iCloud refused, not to be taken again
	watch := func() (string, bool) { return "", false }
	if lio.clipboard != nil {
		fmt.Fprintln(lio.out, "3. Copy it and caltui takes it from the clipboard, or paste or type it here.")
		var last time.Time
		watch = func() (string, bool) {
			if time.Since(last) < 600*time.Millisecond {
				return "", false
			}
			last = time.Now()
			text, ok := lio.clipboard()
			pw := strings.TrimSpace(text)
			if !ok || !appPasswordRe.MatchString(pw) || slices.Contains(rejected, pw) {
				return "", false
			}
			return pw, true
		}
	} else {
		fmt.Fprintln(lio.out, "3. Paste or type it here.")
	}

	for attempt := 1; ; attempt++ {
		fmt.Fprint(lio.out, "   App-specific password: ")
		pw, err := lio.secret(watch)
		if err != nil {
			return err
		}
		pw = cleanPassword(pw)
		if pw == "" {
			return errors.New("no password given")
		}
		if !appPasswordRe.MatchString(pw) {
			fmt.Fprintf(lio.out, "   That does not look like an app-specific password (%s);\n", passwordShape(pw))
			fmt.Fprintln(lio.out, "   they look like abcd-efgh-ijkl-mnop. If it is your normal Apple password, iCloud")
			fmt.Fprintln(lio.out, "   refuses it, and too many refused tries can lock your Apple ID for a while.")
			fmt.Fprint(lio.out, "   Send it anyway? [y/N] ")
			ans, _ := lio.in.ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
				if attempt >= 3 {
					return errors.New("not logged in")
				}
				continue
			}
		}

		fmt.Fprintln(lio.out, "   Checking with iCloud...")
		c := NewClient(lio.server, account, pw)
		home, err := c.Discover(ctx, dav.Calendars)
		if errors.Is(err, ErrAuth) {
			rejected = append(rejected, pw)
			if attempt >= 3 {
				return fmt.Errorf("%w.\nThe Apple ID must be the email you sign in to iCloud with, and the password a\nnew app-specific one (each is shown only once). CALTUI_DEBUG=1 caltui login\nshows iCloud's answer", ErrAuth)
			}
			fmt.Fprintln(lio.out, "   iCloud refused it. Check the Apple ID above, make a new app-specific password")
			fmt.Fprintln(lio.out, "   and copy it (Apple shows each one only once).")
			continue
		}
		if isOffline(err) {
			return fmt.Errorf("iCloud cannot be reached; check the network and try again (%v)", err)
		}
		if err != nil {
			return err
		}
		cals, err := calendarList(ctx, c, home)
		if err != nil {
			return err
		}
		return keepLogin(lio, cfg, account, pw, len(cals))
	}
}

// keepLogin stores a password iCloud accepted.
func keepLogin(lio loginIO, cfg Config, account, pw string, cals int) error {
	where := ""
	if lio.keychain {
		if err := keyring.Set(keyringService, account, pw); err == nil {
			where = "the system keychain"
		}
	}
	if where == "" {
		fmt.Fprintf(lio.out, "There is no keychain here. Keep the password in %s, readable only by you? [y/N] ", passwordFile())
		ans, _ := lio.in.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			return errors.New("the password was not kept; set password_command in " + configPath() + " or CALTUI_PASSWORD instead")
		}
		if err := fsx.WriteFileAtomic(passwordFile(), []byte(pw+"\n"), 0o600); err != nil {
			return err
		}
		where = passwordFile()
	}
	// The first iCloud account is the "account" line; more are added.
	if cfg.Account == "" || strings.EqualFold(cfg.Account, account) {
		if err := setConfigValue("account", account); err != nil {
			return err
		}
	} else if err := addConfigLine(kindICloud, account); err != nil {
		return err
	}
	fmt.Fprintf(lio.out, "\nLogged in as %s with %d calendars. The password is in %s.\n", account, cals, where)
	return nil
}

// logout signs out of one account (ref: "google", an address, ...; may be
// "" when there is only one) and forgets its sign-in and its calendars.
func logout(out io.Writer, cfg Config, ref string) error {
	if len(cfg.Accounts) == 0 {
		fmt.Fprintln(out, "Not signed in to any account.")
		return nil
	}
	var a Account
	if ref == "" {
		if len(cfg.Accounts) > 1 {
			return errors.New("which account? caltui logout google, caltui logout icloud (caltui accounts lists them)")
		}
		a = cfg.Accounts[0]
	} else {
		var err error
		if a, err = cfg.findAccount(ref); err != nil {
			return err
		}
	}
	switch a.Kind {
	case kindGoogle:
		forgetGoogleToken(a.User)
		if err := removeConfigLine(kindGoogle, a.User); err != nil {
			return err
		}
	case kindICloud:
		_ = keyring.Delete(keyringService, a.User)
		if strings.EqualFold(a.User, cfg.Account) {
			os.Remove(passwordFile())
			if err := setConfigValue("account", ""); err != nil {
				return err
			}
		}
		if err := removeConfigLine(kindICloud, a.User); err != nil {
			return err
		}
	}
	if len(cfg.Accounts) == 1 {
		os.Remove(storePath())
	} else if s, err := openStore(); err == nil {
		s.dropAccount(a.ID())
		_ = s.Save()
		s.Close()
	}
	fmt.Fprintf(out, "Signed out of %s (%s); its sign-in and its cached calendars are gone.\n", kindName(a.Kind), a.User)
	if a.Kind == kindICloud && cfg.PasswordCommand != "" && strings.EqualFold(a.User, cfg.Account) {
		fmt.Fprintln(out, "password_command is still set in "+configPath()+".")
	}
	return nil
}

var appPasswordRe = regexp.MustCompile(`^[a-z]{4}-[a-z]{4}-[a-z]{4}-[a-z]{4}$`)

// cleanPassword drops what a paste can wrap around a password: the
// terminal's bracketed-paste markers, other control characters, spaces.
func cleanPassword(pw string) string {
	pw = strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "").Replace(pw)
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, pw)
}

// passwordShape describes a password without giving it away: its length
// and what kinds of characters it has.
func passwordShape(pw string) string {
	var kinds []string
	for _, k := range []struct {
		name string
		is   func(rune) bool
	}{{"uppercase", unicode.IsUpper}, {"digits", unicode.IsDigit},
		{"symbols other than -", func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' }}} {
		if strings.IndexFunc(pw, k.is) >= 0 {
			kinds = append(kinds, k.name)
		}
	}
	shape := fmt.Sprintf("%d characters", len([]rune(pw)))
	if len(kinds) > 0 {
		shape += ", with " + strings.Join(kinds, " and ")
	}
	return shape
}
