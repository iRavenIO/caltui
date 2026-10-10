package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gitlab.com/koushamad/tuikit/auth"
)

// Signing in is tuikit's (one sign-in for all the tools); what is here is
// caltui's part: which kind to add, and what a sign-out removes from the
// cache.

var errNoPassword = errors.New("not signed in: run caltui login")

// login adds an account: kind is "icloud", "google", or "" to ask.
func login(ctx context.Context, lio auth.IO, cfg Config, kind string) error {
	lio.Tool = "caltui"
	if kind == "" {
		fmt.Fprintln(lio.Out, "Which account?  1  iCloud   2  Google")
		fmt.Fprint(lio.Out, "> ")
		ans, _ := lio.In.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(ans)) {
		case "1", "icloud", "i", "apple":
			kind = kindICloud
		case "2", "google", "g", "gmail":
			kind = kindGoogle
		default:
			return errors.New("not signed in: choose 1 (iCloud) or 2 (Google)")
		}
		fmt.Fprintln(lio.Out)
	}
	switch kind {
	case kindGoogle:
		_, err := auth.LoginGoogle(ctx, lio, auth.ScopeCalendar)
		return err
	case kindICloud:
		_, err := auth.LoginICloud(ctx, lio)
		return err
	}
	return fmt.Errorf("caltui signs in to icloud or google, not %q", kind)
}

// logout signs out of one account (ref: "google", an address, ...; may be
// "" when there is only one) and forgets its calendars. The account leaves
// every tool: the sign-in is shared.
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
	if err := auth.Forget(a); err != nil {
		return err
	}
	if len(cfg.Accounts) == 1 {
		os.Remove(storePath())
	} else if s, err := openStore(); err == nil {
		s.dropAccount(a.ID())
		_ = s.Save()
		s.Close()
	}
	fmt.Fprintf(out, "Signed out of %s (%s); its sign-in and its cached calendars are gone.\n", kindName(a.Kind), a.User)
	fmt.Fprintln(out, "The other tools (contui, mailtui) share the sign-in, so it is gone there too.")
	return nil
}
