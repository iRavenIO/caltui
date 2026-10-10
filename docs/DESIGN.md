# caltui: design

Apple Calendar in the terminal: your iCloud calendars, in a window that
looks and works like Calendar on a Mac. Public, MIT, one file per platform
(macOS arm64/amd64, Linux arm64/amd64), released like amtui and watui.

## Goals

- Looks and feels like Apple Calendar: the same views, colours, layout and
  keys, as far as a terminal allows.
- Works with iCloud through CalDAV, on Linux as well as on a Mac. No Mac,
  no browser and no Apple software needed.
- One binary, nothing else to install. Works offline from a local cache.
- Scriptable: commands that print or add events, for scripts and for
  assistants such as susu.

Not in the first version: Reminders (Apple moved them off CalDAV),
other CalDAV servers, inviting people (iCloud would send emails), Windows.
Google comes next (see "Next: Google").

## How it talks to iCloud

- `https://caldav.icloud.com`, HTTP Basic auth with the Apple ID and an
  app-specific password (account.apple.com > Sign-In and Security >
  App-Specific Passwords). The normal password does not work.
- Discovery, once and again when something fails: PROPFIND `/` for
  `current-user-principal`, the principal for `calendar-home-set` (a
  `pNN-caldav.icloud.com` host that differs per account and may change),
  then the home for the calendars: `displayname`, `getctag`, `sync-token`,
  `supported-calendar-component-set` and `apple:calendar-color`
  (`#RRGGBBAA`). Only VEVENT calendars are shown.
- Our own small CalDAV client on `net/http` + `encoding/xml`: the
  Authorization header is set on every request (Go drops it on a redirect
  to another host), at most 4 requests at a time, backoff on 429/503.
- Sync per calendar: compare `getctag`; if it changed, `sync-collection`
  with the stored `sync-token` gives what changed; fetch those with
  `calendar-multiget`. If the token is rejected (403/409), a full resync.
- Writes: PUT `<calendar>/<UID>.ics` with `If-None-Match: *` (new) or
  `If-Match: <etag>` (change); DELETE with `If-Match`. A 412 means
  someone else changed it: fetch it again and show it. The whole VEVENT is
  written back, keeping every property caltui does not understand
  (`X-APPLE-*`, alarms) as it was.
- Parsing and writing iCalendar: `github.com/emersion/go-ical` (pinned).
  Recurrence: `github.com/teambition/rrule-go`, expanded in the client for
  the visible range: RRULE, RDATE, EXDATE, and RECURRENCE-ID overrides.
- Time: TZID through `time.LoadLocation` with `time/tzdata` embedded;
  VTIMEZONE offsets when the name is unknown; floating times in local time;
  all-day events as dates (DTEND exclusive), never shifted by a time zone.

## Logging in, for everyone

`caltui login` asks for the Apple ID and the app-specific password, checks
them against iCloud, and stores the password in the system keychain
(`github.com/zalando/go-keyring`: the macOS Keychain, the Secret Service on
Linux). Where there is no keychain, `password_command` in the config runs a
command that prints it (`pass show icloud`, `secret-tool lookup ...`,
`vault kv get -field=...`), and as a last resort `CALTUI_PASSWORD` or a file
only you can read (refused if others can). caltui says which one it used and
never logs or prints the password. `caltui logout` removes it.

## Local data

`~/.local/share/caltui/` (macOS: the same path, like amtui): a cache of the
calendars and their events with etags and sync tokens (JSON, written
atomically), so the window opens at once and works offline. Changes made
offline wait in an outbox and go out on the next sync. Config:
`~/.config/caltui/config` (key = value): account, password_command,
week start, hours shown, default calendar, default alert, colours on/off.

## The window

Like Calendar on a Mac, in a full terminal (it adapts down to 80x24):

```
 ‹ ›  Today          Day  Week  Month  Year            ⌕ search
┌──────────────┬───────────────────────────────────────────────────────┐
│ October 2026 │      Mon 5   Tue 6   Wed 7   Thu 8   Fri 9   Sat 10  │
│ M T W T F S S│ all-day  ▌Trip to Amsterdam                           │
│       1 2 3 4│ 09:00  ▌Standup ▌        ▌Standup ▌Dentist            │
│ 5 6 7 8 9 ⓾11│ 10:00                                                 │
│ ...          │ 11:00 ─────────────────────────────────── now ──      │
│ ● Home       │ 12:00          ▌Lunch with Ali                        │
│ ● Work       │                                                       │
│ ○ Family     │                                                       │
└──────────────┴───────────────────────────────────────────────────────┘
```

- Toolbar: ‹ › to page, Today, the four views, search.
- Sidebar: a mini month (today in a red circle, the selected days marked)
  and the calendars with their colour; space shows or hides one.
- Day and week: an hour grid, two rows an hour (30 minutes a row), the
  all-day strip on top, events as blocks in their calendar's colour with
  title and time, overlapping events side by side (clusters split into
  columns, each event in the first free column), today's date in red, a red
  line at the current time. It scrolls to the working day.
- Month: a grid of days, events as coloured lines, "+2 more" when they do
  not fit, today in red.
- Year: twelve small months, days with events marked.
- Event details, like the popover: title, date and time, repeat, location,
  calendar, alert, notes; e to edit, delete to remove.
- New or edit: a form with title, start, end (or all-day), repeat, calendar,
  location, alert, notes. Dates and times are typed as they are said:
  "tomorrow 10:00", "fri 14:30", "2026-10-12 9am", "in 2 hours".
- Mouse: click to select, double-click to open, scroll to move.

Keys (Calendar's own where they fit, vim keys as well):

| Key | |
|---|---|
| `1` `2` `3` `4` (`d` `w` `m` `y`) | Day, Week, Month, Year |
| `t` | today |
| `←` `→` (`h` `l`) | the previous / next day (the week or month follows) |
| `↑` `↓` (`k` `j`) | the previous / next event of the day; a week in month and year |
| `[` `]`, `pgup` `pgdn` | the previous / next day, week, month or year |
| `ctrl-u` `ctrl-d` | scroll the hours |
| `enter` | open the selected event (or the day, or the month) |
| `n` | new event (at the selected time) |
| `e` | edit, `x` / `delete` remove (asks first; a repeat asks "only this one or all") |
| `/` | search |
| `tab` | the calendars in the sidebar: `space` shows or hides one |
| `r` | sync now |
| `g` | go to a day (`:goto `) |
| `:` | the command line |
| `?` | every key and command (scrolls) |
| `q` | quit |

Everything can be done from the keyboard. In the month view, enter on a
day lists its events, so each one can be opened, edited or deleted.

The command line works as in vim: `:` and a command. A menu above it
offers what fits the word being typed, filtered as you type: commands,
options with what they do, calendars, settings and, after `:edit`,
`:delete` and `:open`, the events themselves by name, with their day,
time and colour. Tab or up and down choose, enter takes; a chosen event
goes in by its name, never an ID, and caltui keeps which occurrence it
was. Events can also be named by hand, whole or in part, without quotes
(`:edit dentist --at 15:00`); two different events of that name are
listed so a better name can be given. Up and down on an empty line go
through the history (kept in `~/.local/share/caltui/history`). It takes every terminal command
(`:add Lunch --at "mon 1pm"`, `:agenda --days 3`) and the window's own:
`:goto WHEN`, `:today`, `:day` `:week` `:month` `:year`, `:new [TITLE]`,
`:hide NAME`, `:unhide NAME`, `:set KEY VALUE`, `:help [COMMAND]`, `:q`.
`:edit` and `:delete` without a name act on the selected event; deleting
asks first, as `x` does. What a command prints is shown in a box.

Colours come from the calendars themselves (truecolor, with the nearest
256 colours as a fallback), and the rest follows the terminal's theme.

## Commands, for scripts and assistants

```
caltui                          the window
caltui login | logout           the iCloud account
caltui today [--json]           today's events
caltui agenda [--days 7] [--json]
caltui show WHEN [--json]       one day ("tomorrow", "2026-10-12")
caltui search TEXT [--json]
caltui add TITLE --at WHEN [--for 1h | --until WHEN] [--all-day]
           [--cal NAME] [--where TEXT] [--alert 15m] [--notes TEXT]
caltui edit EVENT [--title T] [--at WHEN] [--for 1h | --until WHEN] [--all-day | --timed]
            [--cal NAME] [--where TEXT] [--alert 15m|none] [--notes TEXT]
            [--repeat EVERY|none] [--all]
caltui delete EVENT [--all]     (asks unless --yes; EVENT is a title or an ID)
caltui help [COMMAND]           every command, or one (also COMMAND --help)
caltui calendars [--json]
caltui sync
caltui next [--json]            the next event (for a status bar)
```

Every command reads the cache and syncs first if it is older than a minute;
`add` and `delete` write to iCloud straight away (or to the outbox when
offline). JSON output gives each event an ID that `delete` and `show` take.

## susu

- A `calendar` skill in susu teaches its agent these commands: "what is on
  today", "when am I free on Friday", "add lunch with Ali on Monday at 1pm".
  It adds an event only when Kousha asks, and says what it added.
- Reminders before events through susu's heartbeat: ask `caltui next
  --json` (plain susu, no Claude), and speak "Standup in 10 minutes" before
  each event with an alert, only through susu's one condition (Kousha at
  the computer, not quiet); otherwise it waits like everything else.
- A morning summary on request, as a scheduled task.

## Code

One package, like amtui: `caldav.go` (the client), `ical.go` (parse, write,
round-trip), `recur.go` (expansion), `store.go` (cache, outbox), `sync.go`,
`auth.go` (keychain and fallbacks), `when.go` (dates as they are said),
`layout.go` (week grid columns), `ui_*.go` (Bubble Tea views: day, week,
month, year, details, form, sidebar), `cmd.go` (the commands), `main.go`.
Bubble Tea, Lip Gloss and Bubbles as in amtui; go-ical, rrule-go,
go-keyring; nothing that needs CGO.

Tests: the CalDAV client against a fake iCloud (httptest) that does the
partition redirect, ctag, sync-token and 412; recurrence and time zones
with real-world ICS files (DST changes, all-day, overrides); the week
layout; every command with --json; the UI views rendered to text.

## Release

It must install everywhere with nothing else needed: macOS (Apple Silicon
and Intel) and the common Linux families (Debian, Ubuntu, Fedora,
openSUSE, Alpine, Arch; arm64 and x86_64). Static binaries (CGO off,
time zones embedded) make that possible; the keychain is used where there
is one and the fallbacks cover the rest.

GoReleaser in GitLab CI, as amtui: a `v*` tag publishes the GitLab Release,
the Homebrew cask, signed deb/rpm/apk, AUR (when the key is set), and the
packages site, whose pipeline then installs caltui in Debian, Ubuntu,
Fedora, openSUSE, Alpine and Arch and runs it, to prove each one works. README with install, `caltui login` (with how to make an
app-specific password), the keys and the commands.

## Order of work

1. CalDAV client, discovery, auth, against the fake server; then once
   against the real account (read only).
2. iCalendar parse and write, recurrence, time zones; cache and sync.
3. Commands (`today`, `agenda`, `add` ...), tested against iCloud with a
   calendar made for testing.
4. The window: week, day, month, year, details, form, sidebar.
5. susu: the calendar skill and the reminders.
6. README, release.

## Accounts: iCloud and Google, several at once

caltui holds several accounts side by side, as Apple Calendar does: iCloud
and Google, and more than one of each. Each calendar belongs to one
account; the window groups them under the account, and every command and
`:` command works across all of them.

- Config: `account = ID` (the first iCloud account, as before), more with
  `icloud = APPLE_ID` and `google = ADDRESS` lines. `caltui login` asks
  which kind; `caltui login google` and `caltui login icloud` say it.
  `caltui logout ACCOUNT` removes one; `caltui accounts` lists them.
- The cache records each calendar's account; one written before accounts
  existed becomes the iCloud account's. Each account syncs on its own: one
  that is offline or refuses its login leaves the others syncing, and each
  change in the outbox goes out through its own account.
- A calendar name that two accounts share is named `ACCOUNT/NAME`
  (`Google/Work`); a plain name is enough when it is unique.
- Calendars that cannot be written (Google's holidays, someone else's
  calendar shared to read) are shown, but caltui offers no edit for them.

### Google

- Events over CalDAV: `https://apidata.googleusercontent.com/caldav/v2/
  CALENDAR_ID/events/`, with ctag and sync-collection as with iCloud, so
  parsing, repeats, time zones, writing and the cache are shared. Google's
  CalDAV cannot list a user's calendars, so the list (name, colour, access
  role) comes from the Calendar API's `calendarList`, with the same login.
- Login: OAuth 2 for an installed app, in the browser: `caltui login
  google` opens Google's sign-in, the person picks the account, and Google
  sends the browser back to caltui on `http://127.0.0.1:PORT/` (PKCE, a
  random state). Scopes: Calendar, plus openid and email to know the
  account. The refresh token goes into the keychain like the iCloud
  password (or a file only the user can read); access tokens are renewed
  by themselves.
- caltui's own OAuth client ("Desktop app") lives in a Google Cloud project
  with the Calendar and CalDAV APIs switched on; its ID and secret are set
  at build time (an installed app's secret is not a secret, Google says,
  but it stays out of the repository). Nobody else ever makes a client.
  Until Google verifies the app, sign-in shows an "unverified app" warning;
  verification (a privacy policy page, a short video) is part of the
  public release.
