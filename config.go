package main

import (
	"bufio"
	"errors"
	"fmt"
	"gitlab.com/koushamad/tuikit/notify"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitlab.com/koushamad/tuikit/account"
	"gitlab.com/koushamad/tuikit/fsx"
)

// The config file: ~/.config/caltui/config, one "key = value" a line,
// "#" for comments. caltui changes a value in place and leaves the rest of
// the file as it was.

type Config struct {
	Account         string       // an old "account" line (moved to the shared list)
	Accounts        []Account    // the shared accounts (tuikit's ~/.config/tui/accounts)
	PasswordCommand string       // an old password_command (moved too)
	DefaultCalendar string       // where new events go
	DefaultAlert    int          // minutes before; -1 for none
	WeekStart       time.Weekday // Monday or Sunday
	DayStart        int          // the hour the day and week views scroll to
	Colors          bool
	Birthdays       bool   // the Birthdays calendar from contui's contacts
	Notify          string // caltui watch tells new events and reminders: off, susu, or a command

	oldAccounts        []Account // account lines caltui kept before the shared list
	oldPasswordCommand string
}

var configKeys = map[string]string{
	"default_calendar": "where new events go",
	"default_alert":    "an alert before new events: 15m, 1h, none",
	"week_start":       "monday or sunday",
	"day_start":        "the hour the day and week scroll to (0-23)",
	"colors":           "on or off",
	"birthdays":        "on or off: the Birthdays calendar from contui's contacts",
	"notify":           "what caltui watch tells new events and reminders to: off, susu, or a command",
}

func configDir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "caltui")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "caltui")
}

func configPath() string { return filepath.Join(configDir(), "config") }

func defaultConfig() Config {
	return Config{DefaultAlert: -1, WeekStart: time.Monday, DayStart: 8, Colors: true, Birthdays: true}
}

// loadConfig reads the config; a missing file is the defaults.
func loadConfig() (Config, error) {
	cfg := defaultConfig()
	f, err := os.Open(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return cfg, cfg.loadAccounts()
	}
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		key, val, ok := configLine(sc.Text())
		if !ok {
			continue
		}
		if err := cfg.set(key, val); err != nil {
			return cfg, fmt.Errorf("%s line %d: %v", configPath(), n, err)
		}
	}
	if err := sc.Err(); err != nil {
		return cfg, err
	}
	return cfg, cfg.loadAccounts()
}

// loadAccounts moves caltui's own old accounts over, then reads the shared
// list.
func (c *Config) loadAccounts() error {
	adoptOldAccounts(c)
	list, opts, err := account.Load()
	if err != nil {
		return err
	}
	c.Accounts, c.PasswordCommand = list, opts.PasswordCommand
	birthdaysOn = c.Birthdays
	return nil
}

func configLine(line string) (key, val string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	key, val, ok = strings.Cut(line, "=")
	return strings.TrimSpace(key), strings.TrimSpace(val), ok
}

func (c *Config) set(key, val string) error {
	switch key {
	case "account": // before the shared accounts
		c.Account = val
		c.oldAccounts = append(c.oldAccounts, Account{Kind: kindICloud, User: val})
	case kindICloud, kindGoogle:
		c.oldAccounts = append(c.oldAccounts, Account{Kind: key, User: val})
	case "password_command": // before the shared accounts
		c.oldPasswordCommand = val
	case "default_calendar":
		c.DefaultCalendar = val
	case "default_alert":
		if val == "" || strings.EqualFold(val, "none") {
			c.DefaultAlert = -1
			return nil
		}
		d, err := parseDuration(val)
		if err != nil || d < 0 {
			return fmt.Errorf("default_alert: %q is not a time like 15m", val)
		}
		c.DefaultAlert = int(d / time.Minute)
	case "week_start":
		switch strings.ToLower(val) {
		case "monday", "mon":
			c.WeekStart = time.Monday
		case "sunday", "sun":
			c.WeekStart = time.Sunday
		default:
			return fmt.Errorf("week_start is monday or sunday, not %q", val)
		}
	case "day_start":
		h, err := strconv.Atoi(val)
		if err != nil || h < 0 || h > 23 {
			return fmt.Errorf("day_start is an hour 0-23, not %q", val)
		}
		c.DayStart = h
	case "notify":
		if err := notify.Valid(val); err != nil {
			return err
		}
		c.Notify = val
	case "birthdays":
		c.Birthdays = val != "off" && val != "false" && val != "no"
	case "colors":
		c.Colors = val != "off" && val != "false" && val != "no"
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	return nil
}

// setConfigValue changes one value in the file (or adds it); "" removes it.
func setConfigValue(key, val string) error {
	if _, ok := configKeys[key]; !ok {
		return fmt.Errorf("unknown setting %q", key)
	}
	if val != "" {
		probe := defaultConfig()
		if err := probe.set(key, val); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(configPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var out []string
	done := false
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if k, _, ok := configLine(line); ok && k == key {
			if !done && val != "" {
				out = append(out, key+" = "+val)
			}
			done = true
			continue
		}
		if line != "" || len(out) > 0 {
			out = append(out, line)
		}
	}
	if !done && val != "" {
		out = append(out, key+" = "+val)
	}
	return fsx.WriteFileAtomic(configPath(), []byte(strings.Join(out, "\n")+"\n"), 0o600)
}

// addConfigLine adds "key = val" unless it is there; removeConfigLine
// takes every such line out. They keep the accounts, which may repeat.
func addConfigLine(key, val string) error {
	data, err := os.ReadFile(configPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := configLine(line); ok && k == key && strings.EqualFold(v, val) {
			return nil
		}
	}
	text := strings.TrimRight(string(data), "\n")
	if text != "" {
		text += "\n"
	}
	return fsx.WriteFileAtomic(configPath(), []byte(text+key+" = "+val+"\n"), 0o600)
}

func removeConfigLine(key, val string) error {
	data, err := os.ReadFile(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if k, v, ok := configLine(line); ok && k == key && strings.EqualFold(v, val) {
			continue
		}
		out = append(out, line)
	}
	return fsx.WriteFileAtomic(configPath(), []byte(strings.Join(out, "\n")+"\n"), 0o600)
}
