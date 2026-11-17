package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"gitlab.com/koushamad/tuikit/auth"
	"gitlab.com/koushamad/tuikit/ui"
	"golang.org/x/term"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

const usage = `caltui: Apple Calendar in the terminal, for iCloud and Google

  caltui                          the calendar window
  caltui login [icloud|google]    add an account: iCloud (app-specific password)
                                  or Google (sign-in in the browser)
  caltui logout [ACCOUNT]         remove one: caltui logout google
  caltui accounts                 the accounts and their calendars
  caltui today [--json]           today's events
  caltui agenda [--days 7] [--from WHEN] [--json]
  caltui show WHEN [--json]       one day: tomorrow, fri, 2026-10-12
  caltui search TEXT [--json]
  caltui add TITLE --at WHEN [--for 1h | --until WHEN] [--all-day]
             [--cal NAME] [--where TEXT] [--alert 15m|none] [--notes TEXT]
             [--repeat daily|weekly|monthly|yearly] [--json]
  caltui edit EVENT [--title T] [--at WHEN] [--for 1h | --until WHEN] [--all-day]
             [--cal NAME] [--where TEXT] [--alert 15m|none] [--notes TEXT]
             [--repeat EVERY|none] [--all] [--json]
  caltui delete EVENT [--all] [--yes]
  caltui attach EVENT FILE... [--json]   keep files on an event (this computer only)
  caltui files EVENT [--json]     the files kept on an event
  caltui detach EVENT NAME [--yes]
  caltui calendars [--json]
  caltui sync
  caltui next [--json]            the next event, for a status bar
  caltui watch                    stay in the background: sync, and tell new events
                                  and reminders (caltui config notify susu)
  caltui config [KEY [VALUE]]     settings (see caltui config)
  caltui version

caltui help COMMAND (or COMMAND --help) explains one command; in the window,
? shows every key.

WHEN is said as you would say it: "tomorrow 10:00", "fri 2pm", "next monday",
"oct 12", "2026-10-12 9am", "in 2 hours".
`

func main() {
	cmd, args := "", []string(nil)
	if len(os.Args) > 1 {
		cmd, args = os.Args[1], os.Args[2:]
	}
	if err := dispatch(cmd, args); err != nil {
		fmt.Fprintln(os.Stderr, "caltui:", err)
		os.Exit(1)
	}
}

func dispatch(cmd string, args []string) error {
	switch cmd {
	case "":
		return runWindow()
	case "-h", "--help", "help":
		if len(args) > 0 {
			return printCommandHelp(os.Stdout, args[0])
		}
		fmt.Print(usage)
		return nil
	case "-v", "--version", "version":
		fmt.Println("caltui", version)
		return nil
	case "login", "logout", "config", "accounts":
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
			return printCommandHelp(os.Stdout, cmd)
		}
	}
	switch cmd {
	case "login":
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		lio := auth.IO{Tool: "caltui", In: bufio.NewReader(os.Stdin), Out: os.Stdout, Keychain: true}
		if term.IsTerminal(int(os.Stdin.Fd())) {
			lio.Open = auth.OpenURL
			if auth.CanReadClipboard() {
				lio.Clipboard = auth.ReadClipboard
			}
			lio.Secret = func(watch func() (string, bool)) (string, error) {
				pw, err := auth.ReadSecret(os.Stdin, os.Stdout, watch)
				if err == nil && pw != "" {
					fmt.Printf("   (%d characters)\n", len([]rune(auth.CleanPassword(pw))))
				}
				return pw, err
			}
		} else {
			// Piped in (scripts): the Apple ID line, then the password line.
			lio.Secret = func(func() (string, bool)) (string, error) {
				line, err := lio.In.ReadString('\n')
				if line == "" {
					return "", err
				}
				return line, nil
			}
		}
		kind := ""
		if len(args) > 0 {
			kind = strings.ToLower(args[0])
		}
		return login(context.Background(), lio, cfg, kind)
	case "logout":
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		return logout(os.Stdout, cfg, strings.Join(args, " "))
	case "accounts":
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		return accountsCmd(os.Stdout, cfg)
	case "config":
		return configCmd(args)
	}
	if ok, err := newApp().run(cmd, args); ok {
		return err
	}
	return fmt.Errorf("unknown command %q; see caltui help", cmd)
}

func runWindow() error {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("the window needs a terminal; see caltui help for the commands")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	mode := ui.Colors256
	switch {
	case !cfg.Colors || os.Getenv("NO_COLOR") != "":
		mode = ui.ColorsOff
	case strings.Contains(os.Getenv("COLORTERM"), "truecolor") || strings.Contains(os.Getenv("COLORTERM"), "24bit"):
		mode = ui.ColorsTrue
	}
	m := newModel(cfg, time.Now, mode, lipgloss.HasDarkBackground())
	_, err = tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	return err
}

func configCmd(args []string) error {
	cfg, err := loadConfig()
	if err != nil && len(args) < 2 {
		return err
	}
	switch len(args) {
	case 0:
		fmt.Println("Settings in", configPath()+":")
		for _, k := range []string{"default_calendar", "default_alert", "week_start", "day_start", "colors", "birthdays", "notify"} {
			fmt.Printf("  %-17s %-22s %s\n", k, configValue(cfg, k), configKeys[k])
		}
		return nil
	case 1:
		if _, ok := configKeys[args[0]]; !ok {
			return fmt.Errorf("unknown setting %q", args[0])
		}
		fmt.Println(configValue(cfg, args[0]))
		return nil
	}
	return setConfigValue(args[0], strings.Join(args[1:], " "))
}

func configValue(c Config, key string) string {
	switch key {
	case "account":
		return c.Account
	case "password_command":
		return c.PasswordCommand
	case "default_calendar":
		return c.DefaultCalendar
	case "default_alert":
		if c.DefaultAlert < 0 {
			return "none"
		}
		return fmt.Sprintf("%dm", c.DefaultAlert)
	case "week_start":
		return strings.ToLower(c.WeekStart.String())
	case "day_start":
		return fmt.Sprint(c.DayStart)
	case "notify":
		if c.Notify == "" {
			return "off"
		}
		return c.Notify
	case "birthdays":
		if c.Birthdays {
			return "on"
		}
		return "off"
	case "colors":
		if c.Colors {
			return "on"
		}
		return "off"
	}
	return ""
}

func accountsCmd(w io.Writer, cfg Config) error {
	if len(cfg.Accounts) == 0 {
		fmt.Fprintln(w, "No accounts yet: caltui login icloud, or caltui login google.")
		return nil
	}
	s, _, _ := loadSnapshot()
	for _, a := range cfg.Accounts {
		n := 0
		if s != nil {
			for _, c := range s.Collections {
				if c.Account == a.ID() {
					n++
				}
			}
		}
		fmt.Fprintf(w, "%-7s %s  (%d calendars)\n", kindName(a.Kind), a.User, n)
	}
	return nil
}
