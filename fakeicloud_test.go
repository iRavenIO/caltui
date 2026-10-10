package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gitlab.com/koushamad/tuikit/dav"
)

// fakeICloud is a small stand-in for iCloud CalDAV: a front host that knows
// the principal and points to a partition host (like pNN-caldav.icloud.com)
// that holds the calendars. Both demand Basic auth.
type fakeICloud struct {
	front, part *httptest.Server
	user, pass  string

	mu       sync.Mutex
	objects  map[string]map[string]fakeObj // calendar -> name -> object
	token    int
	deleted  map[string][]string // calendar -> names deleted since a token
	rejectTk bool                // answer the next sync with 403 (token gone)
	puts     int
}

type fakeObj struct {
	etag string
	data string
}

func newFakeICloud(t *testing.T) *fakeICloud {
	f := &fakeICloud{user: "kousha@example.com", pass: "abcd-efgh-ijkl-mnop",
		objects: map[string]map[string]fakeObj{"home": {}, "work": {}, "reminders": {}},
		deleted: map[string][]string{}}
	f.part = httptest.NewServer(http.HandlerFunc(f.partition))
	f.front = httptest.NewServer(http.HandlerFunc(f.frontDoor))
	t.Cleanup(func() { f.front.Close(); f.part.Close() })
	return f
}

func (f *fakeICloud) authed(w http.ResponseWriter, r *http.Request) bool {
	u, p, ok := r.BasicAuth()
	if !ok || u != f.user || p != f.pass {
		w.WriteHeader(401)
		return false
	}
	return true
}

func ms(body string) string {
	return `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/" xmlns:a="http://apple.com/ns/ical/">` + body + `</d:multistatus>`
}

func (f *fakeICloud) frontDoor(w http.ResponseWriter, r *http.Request) {
	if !f.authed(w, r) {
		return
	}
	body, _ := io.ReadAll(r.Body)
	w.WriteHeader(207)
	switch {
	case strings.Contains(string(body), "current-user-principal"):
		fmt.Fprint(w, ms(`<d:response><d:href>/</d:href><d:propstat><d:prop><d:current-user-principal><d:href>/123/principal/</d:href></d:current-user-principal></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`))
	case strings.Contains(string(body), "calendar-home-set"):
		fmt.Fprint(w, ms(`<d:response><d:href>/123/principal/</d:href><d:propstat><d:prop><c:calendar-home-set><d:href>`+f.part.URL+`/123/calendars/</d:href></c:calendar-home-set></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`))
	}
}

var hrefRe = regexp.MustCompile(`<d:href>([^<]+)</d:href>`)

func (f *fakeICloud) partition(w http.ResponseWriter, r *http.Request) {
	if !f.authed(w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/") // 123 calendars <cal> [name]
	switch {
	case r.Method == "PROPFIND" && len(parts) == 2:
		var b strings.Builder
		b.WriteString(`<d:response><d:href>/123/calendars/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
		for _, c := range []struct{ id, name, color, comp string }{
			{"home", "Home", "#FF2D55FF", "VEVENT"}, {"work", "Work", "#1BADF8", "VEVENT"}, {"reminders", "Tasks", "#FFCC00FF", "VTODO"}} {
			fmt.Fprintf(&b, `<d:response><d:href>/123/calendars/%s/</d:href><d:propstat><d:prop><d:displayname>%s</d:displayname><d:resourcetype><d:collection/><c:calendar/></d:resourcetype><cs:getctag>ct%d</cs:getctag><d:sync-token>tk%d</d:sync-token><a:calendar-color>%s</a:calendar-color><c:supported-calendar-component-set><c:comp name="%s"/></c:supported-calendar-component-set></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`,
				c.id, c.name, f.token, f.token, c.color, c.comp)
		}
		w.WriteHeader(207)
		fmt.Fprint(w, ms(b.String()))
	case r.Method == "REPORT" && strings.Contains(string(body), "sync-collection"):
		if f.rejectTk {
			f.rejectTk = false
			w.WriteHeader(403)
			return
		}
		cal := parts[2]
		since := -1
		if m := regexp.MustCompile(`<d:sync-token>tk(\d+)</d:sync-token>`).FindStringSubmatch(string(body)); m != nil {
			since, _ = strconv.Atoi(m[1])
		}
		var b strings.Builder
		for name, o := range f.objects[cal] {
			fmt.Fprintf(&b, `<d:response><d:href>/123/calendars/%s/%s</d:href><d:propstat><d:prop><d:getetag>%s</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, cal, name, o.etag)
		}
		if since >= 0 {
			for _, name := range f.deleted[cal] {
				fmt.Fprintf(&b, `<d:response><d:href>/123/calendars/%s/%s</d:href><d:status>HTTP/1.1 404 Not Found</d:status></d:response>`, cal, name)
			}
		}
		w.WriteHeader(207)
		fmt.Fprint(w, ms(b.String()+fmt.Sprintf(`<d:sync-token>tk%d</d:sync-token>`, f.token)))
	case r.Method == "REPORT" && strings.Contains(string(body), "calendar-multiget"):
		cal := parts[2]
		var b strings.Builder
		for _, m := range hrefRe.FindAllStringSubmatch(string(body), -1) {
			name := m[1][strings.LastIndex(m[1], "/")+1:]
			if o, ok := f.objects[cal][name]; ok {
				fmt.Fprintf(&b, `<d:response><d:href>%s</d:href><d:propstat><d:prop><d:getetag>%s</d:getetag><c:calendar-data>%s</c:calendar-data></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, m[1], o.etag, dav.XMLEscape(o.data))
			}
		}
		w.WriteHeader(207)
		fmt.Fprint(w, ms(b.String()))
	case r.Method == "PUT" && len(parts) == 4:
		cal, name := parts[2], parts[3]
		cur, exists := f.objects[cal][name]
		if (r.Header.Get("If-None-Match") == "*" && exists) || (r.Header.Get("If-Match") != "" && (!exists || cur.etag != r.Header.Get("If-Match"))) {
			w.WriteHeader(412)
			return
		}
		f.puts++
		f.token++
		etag := fmt.Sprintf(`"e%d"`, f.puts)
		f.objects[cal][name] = fakeObj{etag: etag, data: string(body)}
		w.Header().Set("ETag", etag)
		w.WriteHeader(201)
	case r.Method == "DELETE" && len(parts) == 4:
		cal, name := parts[2], parts[3]
		cur, exists := f.objects[cal][name]
		if !exists {
			w.WriteHeader(404)
			return
		}
		if m := r.Header.Get("If-Match"); m != "" && m != cur.etag {
			w.WriteHeader(412)
			return
		}
		delete(f.objects[cal], name)
		f.deleted[cal] = append(f.deleted[cal], name)
		f.token++
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}
