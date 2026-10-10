# caltui

Apple Calendar in the terminal, for iCloud and Google. Day, week, month and year views, every calendar of every account side by side, a Birthdays calendar from your contacts, and changes made offline sent when you are back.

It looks and works like Apple's own app, and adds vim's keys: `j` `k`, `gg`
`G`, `h` `l` between columns, `/` to search, `?` for every key, and a `:`
command line with a menu that completes as you type.

## Usage

```
caltui: Apple Calendar in the terminal, for iCloud and Google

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
  caltui calendars [--json]
  caltui sync
  caltui next [--json]            the next event, for a status bar
  caltui config [KEY [VALUE]]     settings (see caltui config)
  caltui version

caltui help COMMAND (or COMMAND --help) explains one command; in the window,
? shows every key.

WHEN is said as you would say it: "tomorrow 10:00", "fri 2pm", "next monday",
"oct 12", "2026-10-12 9am", "in 2 hours".
```

Every command takes `--json` where it reads, for scripts and assistants.

## Signing in

One sign-in serves every tool of the family (caltui, contui, mailtui): the
accounts are listed in `~/.config/tui/accounts`, the secrets are kept in the
system keychain under "tui".

- **iCloud**: an app-specific password. `caltui login icloud` opens Apple's page
  in the browser, says what to click, and takes the new password from the
  clipboard.
- **Google**: `caltui login google` opens Google's sign-in in the browser and
  comes back by itself; no client ID to make.

## Build from source

```
git clone https://gitlab.com/koushamad/caltui.git
cd caltui
CGO_ENABLED=0 go build -o caltui .
```

Google sign-in needs an OAuth client. Release builds carry one; a build of
your own reads `TUI_GOOGLE_CLIENT_ID` and `TUI_GOOGLE_CLIENT_SECRET` from the
environment. iCloud works without it.

## License

MIT
