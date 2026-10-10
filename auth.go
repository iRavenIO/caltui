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
)

// The app-specific password, from wherever this system can keep it. In
// order: password_command from the config, $CALTUI_PASSWORD, the system
// keychain (macOS Keychain, Secret Service on Linux), and a file only the
// user can read. caltui never prints or logs it.

const keyringService = "caltui"

var errNoPassword = errors.New("not logged in: run caltui login")

func passwordFile() string { return filepath.Join(configDir(), "password") }

// password finds the password and says where it came from.
func password(cfg Config) (pw, source string, err error) {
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
	if cfg.Account == "" {
		return "", "", errNoPassword
	}
	if pw, err := keyring.Get(keyringService, cfg.Account); err == nil && pw != "" {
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

// client is a CalDAV client for the logged-in account.
func client(cfg Config) (*Client, error) {
	pw, _, err := password(cfg)
	if err != nil {
		return nil, err
	}
	return NewClient(iCloudURL, cfg.Account, pw), nil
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
func login(ctx context.Context, lio loginIO, cfg Config) error {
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
		home, err := c.Discover(ctx)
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
		cals, err := c.Calendars(ctx, home)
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
		if err := writeFileAtomic(passwordFile(), []byte(pw+"\n"), 0o600); err != nil {
			return err
		}
		where = passwordFile()
	}
	if err := setConfigValue("account", account); err != nil {
		return err
	}
	if account != cfg.Account {
		// Another account: the old cache is not this one's.
		os.Remove(storePath())
	}
	fmt.Fprintf(lio.out, "\nLogged in as %s with %d calendars. The password is in %s.\n", account, cals, where)
	return nil
}

// logout forgets the password and the cached calendars.
func logout(out io.Writer, cfg Config) error {
	if cfg.Account != "" {
		_ = keyring.Delete(keyringService, cfg.Account)
	}
	os.Remove(passwordFile())
	os.Remove(storePath())
	if err := setConfigValue("account", ""); err != nil {
		return err
	}
	fmt.Fprintln(out, "Logged out; the password and the cached calendars are gone.")
	if cfg.PasswordCommand != "" {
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
