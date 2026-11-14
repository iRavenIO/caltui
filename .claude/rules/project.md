# caltui

Shared standard for all our tools (platforms, design, accounts, releases): `../tuikit/.claude/rules/project.md`. Read it before working here.

- caltui is the reference for the design of all our tools.
- iCloud: CalDAV with the app-specific password named "tui", shared by all our Apple tools. Reminders are not reachable with it.
- Google: browser sign-in with our own OAuth client (Vault `kv/platform/caltui-google`, injected at build with `-ldflags -X main.googleClientID` and `-X main.googleClientSecret`). Users never create their own client ID.
- The Google app (project caltui-511219) is in testing, so sign-ins end after 7 days; `caltui login google` renews. Gmail scopes are restricted.
- Login is guided: caltui opens the page, says what to click and takes the password from the clipboard.
- `caltui watch` tells susu about new events and reminder times. susu changes the calendar only when Kousha asks.
