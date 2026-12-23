package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Needs a disposable PostgreSQL database in TEST_DATABASE_URL. All tables in it are dropped.
type app struct {
	*testing.T
	store *Store
	srv   *Server
	http  *httptest.Server
	logs  *bytes.Buffer
}

func setup(t *testing.T) *app {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is not set")
	}
	db, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `DROP TABLE IF EXISTS sessions, uploads, reports, settings, schema_migrations`); err != nil {
		t.Fatal(err)
	}
	a := &app{T: t, logs: &bytes.Buffer{}, store: &Store{db: db, dir: t.TempDir(), maxTotal: 100 << 20}}
	slog.SetDefault(slog.New(slog.NewTextHandler(a.logs, nil)))
	for range 2 { // the second run must be a no-op
		if err := a.store.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	a.srv = &Server{store: a.store, cfg: Config{MaxUpload: 1 << 30, MaxDownloads: 1000, UploadsEnabled: true,
		CreatesPerHour: 1000, BytesPerHour: 1 << 40, ReadsPerHour: 100000, MissesPerHour: 100000, ReportsPerHour: 1000}}
	a.http = httptest.NewServer(a.srv.Handler())
	t.Cleanup(func() { a.http.Close(); db.Close() })
	return a
}

func (a *app) call(method, path, token string, body []byte) (int, []byte) {
	req, err := http.NewRequest(method, a.http.URL+"/api/v1"+path, bytes.NewReader(body))
	if err != nil {
		a.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, out
}

func (a *app) want(code int, method, path, token string, body []byte) []byte {
	a.Helper()
	got, out := a.call(method, path, token, body)
	if got != code {
		a.Fatalf("%s %s: got %d %s, want %d", method, path, got, out, code)
	}
	return out
}

func field(b []byte, name string) string {
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	s, _ := m[name].(string)
	return s
}

type file struct{ id, upload, access, del string }

func body(f file, size int64, downloads, ttl int) []byte {
	enc := base64.RawURLEncoding.EncodeToString
	b, _ := json.Marshal(map[string]any{"size": size, "meta": make([]byte, metaSize),
		"access_hash": enc(hashToken(f.access)), "delete_hash": enc(hashToken(f.del)), "max_downloads": downloads, "ttl_seconds": ttl})
	return b
}

func (a *app) create(size int64, downloads int) file {
	a.Helper()
	f := file{access: randomToken(32), del: randomToken(32)}
	out := a.want(201, "POST", "/uploads", "", body(f, size, downloads, 604800))
	f.id, f.upload = field(out, "id"), field(out, "upload_token")
	return f
}

func (a *app) ready(downloads int) file {
	a.Helper()
	f := a.create(5, downloads)
	a.want(204, "PUT", "/uploads/"+f.id+"/chunks/0", f.upload, make([]byte, 5+chunkOverhead))
	a.want(200, "POST", "/uploads/"+f.id+"/complete", f.upload, nil)
	return f
}

func (a *app) erased(f file) {
	a.Helper()
	if _, err := os.Stat(filepath.Join(a.store.dir, f.id)); !os.IsNotExist(err) {
		a.Fatalf("contents still on disk: %v", err)
	}
	var n int
	if err := a.store.db.QueryRow(a.Context(), `SELECT (SELECT count(*) FROM uploads WHERE id=$1) + (SELECT count(*) FROM sessions WHERE upload_id=$1)`, f.id).Scan(&n); err != nil || n != 0 {
		a.Fatalf("rows left: %d %v", n, err)
	}
}

func (a *app) exec(sql string, args ...any) {
	a.Helper()
	if _, err := a.store.db.Exec(a.Context(), sql, args...); err != nil {
		a.Fatal(err)
	}
}

func (a *app) cleanup() {
	a.Helper()
	if _, err := a.store.Cleanup(a.Context()); err != nil {
		a.Fatal(err)
	}
}

func TestTwoChunksThenBurn(t *testing.T) {
	a := setup(t)
	f := a.create(chunkSize+3, 1)
	first, last := bytes.Repeat([]byte{7}, chunkSize+chunkOverhead), bytes.Repeat([]byte{9}, 3+chunkOverhead)
	up := "/uploads/" + f.id
	a.want(204, "PUT", up+"/chunks/1", f.upload, last)
	a.want(409, "POST", up+"/complete", f.upload, nil)
	a.want(404, "GET", "/files/"+f.id, f.access, nil)
	a.want(204, "PUT", up+"/chunks/0", f.upload, first)
	a.want(204, "PUT", up+"/chunks/0", f.upload, first) // retry is harmless
	a.want(200, "POST", up+"/complete", f.upload, nil)
	a.want(404, "PUT", up+"/chunks/0", f.upload, first) // sealed once complete

	for range 3 { // looking does not use a download
		a.want(200, "GET", "/files/"+f.id, f.access, nil)
	}
	s := field(a.want(201, "POST", "/files/"+f.id+"/downloads", f.access, nil), "session")
	a.want(404, "POST", "/files/"+f.id+"/downloads", f.access, nil)
	a.cleanup() // must not interrupt an open session
	for range 2 {
		if got := a.want(200, "GET", "/files/"+f.id+"/chunks/0", s, nil); !bytes.Equal(got, first) {
			t.Fatal("chunk 0 differs")
		}
	}
	if got := a.want(200, "GET", "/files/"+f.id+"/chunks/1", s, nil); !bytes.Equal(got, last) {
		t.Fatal("chunk 1 differs")
	}
	a.want(404, "GET", "/files/"+f.id+"/chunks/2", s, nil)
	a.want(204, "POST", "/files/"+f.id+"/finish", s, nil)
	a.want(404, "GET", "/files/"+f.id+"/chunks/0", s, nil)
	a.erased(f)
}

func TestOnlyOneOfManyDownloadsWins(t *testing.T) {
	a := setup(t)
	f := a.ready(1)
	var wg sync.WaitGroup
	codes := make([]int, 40)
	for i := range codes {
		wg.Go(func() { codes[i], _ = a.call("POST", "/files/"+f.id+"/downloads", f.access, nil) })
	}
	wg.Wait()
	won := 0
	for _, c := range codes {
		if c == 201 {
			won++
		} else if c != 404 {
			t.Errorf("unexpected status %d", c)
		}
	}
	if won != 1 {
		t.Fatalf("%d downloads started, want 1", won)
	}
}

func TestSeveralDownloads(t *testing.T) {
	a := setup(t)
	f := a.ready(2)
	start := func() string {
		return field(a.want(201, "POST", "/files/"+f.id+"/downloads", f.access, nil), "session")
	}
	one, two := start(), start()
	a.want(204, "POST", "/files/"+f.id+"/finish", one, nil)
	a.want(200, "GET", "/files/"+f.id+"/chunks/0", two, nil) // the other reader is unaffected
	a.want(204, "POST", "/files/"+f.id+"/finish", two, nil)
	a.erased(f)
}

func TestTokensAreRequiredAndSeparate(t *testing.T) {
	a := setup(t)
	f, other := a.ready(1), a.ready(1)
	for _, tok := range []string{"", f.del, f.upload, other.access, randomToken(32)} {
		a.want(404, "GET", "/files/"+f.id, tok, nil)
		a.want(404, "POST", "/files/"+f.id+"/downloads", tok, nil)
		a.want(404, "GET", "/files/"+f.id+"/chunks/0", tok, nil)
	}
	otherSession := field(a.want(201, "POST", "/files/"+other.id+"/downloads", other.access, nil), "session")
	a.want(404, "GET", "/files/"+f.id+"/chunks/0", otherSession, nil)
	for _, tok := range []string{"", f.access, other.del} {
		a.want(404, "DELETE", "/files/"+f.id, tok, nil)
	}
	a.want(204, "DELETE", "/files/"+f.id, f.del, nil)
	a.erased(f)
}

func TestPasswordProtectedFile(t *testing.T) {
	a := setup(t)
	f, link := file{access: randomToken(32), del: randomToken(32)}, randomToken(32)
	hash := base64.RawURLEncoding.EncodeToString(hashToken(link))
	var in map[string]any
	_ = json.Unmarshal(body(f, 5, 1, 3600), &in)
	in["link_hash"] = hash
	b, _ := json.Marshal(in)
	out := a.want(201, "POST", "/uploads", "", b)
	f.id, f.upload = field(out, "id"), field(out, "upload_token")
	a.want(204, "PUT", "/uploads/"+f.id+"/chunks/0", f.upload, make([]byte, 5+chunkOverhead))
	a.want(200, "POST", "/uploads/"+f.id+"/complete", f.upload, nil)

	// The link alone reveals only that a password is needed, and cannot burn the file.
	got := a.want(401, "GET", "/files/"+f.id, link, nil)
	if s := strings.TrimSpace(string(got)); s != `{"error":"password_required"}` {
		t.Fatalf("link alone revealed %s", s)
	}
	a.want(404, "POST", "/files/"+f.id+"/downloads", link, nil)
	a.want(404, "GET", "/files/"+f.id, randomToken(32), nil)
	a.want(200, "GET", "/files/"+f.id, f.access, nil)
	a.want(201, "POST", "/files/"+f.id+"/downloads", f.access, nil)
	a.want(404, "GET", "/files/"+f.id, link, nil) // spent, so not even that is revealed

	for _, bad := range []any{"short", in["access_hash"]} {
		in["link_hash"] = bad
		b, _ := json.Marshal(in)
		a.want(400, "POST", "/uploads", "", b)
	}
}

func TestGuessingIsLimited(t *testing.T) {
	a := setup(t)
	f := a.ready(5)
	a.srv.cfg.MissesPerHour = 3
	for range 10 {
		a.want(200, "GET", "/files/"+f.id, f.access, nil) // correct tokens never count
	}
	a.want(404, "GET", "/files/"+f.id, randomToken(32), nil)
	a.want(404, "POST", "/files/"+f.id+"/downloads", randomToken(32), nil)
	a.want(404, "GET", "/files/"+f.id, randomToken(32), nil)
	a.want(429, "GET", "/files/"+f.id, randomToken(32), nil)
	a.want(429, "GET", "/files/"+f.id, f.access, nil)
}

func TestExpiry(t *testing.T) {
	a := setup(t)
	idle, open, stale := a.ready(5), a.ready(5), a.create(5, 1)
	s := field(a.want(201, "POST", "/files/"+open.id+"/downloads", open.access, nil), "session")
	a.exec(`UPDATE uploads SET expires_at = now() - interval '1 second'`)
	a.want(404, "GET", "/files/"+idle.id, idle.access, nil) // refused before cleanup runs
	a.want(404, "POST", "/files/"+open.id+"/downloads", open.access, nil)
	a.want(404, "PUT", "/uploads/"+stale.id+"/chunks/0", stale.upload, make([]byte, 5+chunkOverhead))
	a.cleanup()
	a.erased(idle)
	a.erased(stale)
	a.want(200, "GET", "/files/"+open.id+"/chunks/0", s, nil)
	a.exec(`UPDATE sessions SET expires_at = now()`)
	a.exec(`UPDATE uploads SET sessions_until = now()`)
	a.want(404, "GET", "/files/"+open.id+"/chunks/0", s, nil)
	a.cleanup()
	a.cleanup()
	a.erased(open)
}

func TestLifetimeIsCappedAtSevenDays(t *testing.T) {
	a := setup(t)
	a.ready(1)
	var ok bool
	if err := a.store.db.QueryRow(t.Context(), `SELECT expires_at <= now() + interval '7 days' FROM uploads`).Scan(&ok); err != nil || !ok {
		t.Fatal("lifetime too long", err)
	}
}

func TestInterruptedPurgeResumes(t *testing.T) {
	a := setup(t)
	f := a.ready(1)
	a.exec(`UPDATE uploads SET state = 'deleting'`) // as if the process stopped before removing contents
	a.want(404, "GET", "/files/"+f.id, f.access, nil)
	a.cleanup()
	a.erased(f)
}

func TestContentsWithoutARowAreRemoved(t *testing.T) {
	a := setup(t)
	lost, kept, uploading := a.ready(1), a.ready(1), a.create(5, 1)
	unrelated := filepath.Join(a.store.dir, "lost+found")
	if err := os.Mkdir(unrelated, 0o700); err != nil {
		t.Fatal(err)
	}
	a.exec(`DELETE FROM uploads WHERE id = $1`, lost.id)
	a.cleanup()
	a.erased(lost)
	a.want(200, "GET", "/files/"+kept.id, kept.access, nil)
	a.want(204, "PUT", "/uploads/"+uploading.id+"/chunks/0", uploading.upload, make([]byte, 5+chunkOverhead))
	if _, err := os.Stat(unrelated); err != nil {
		t.Error("removed a folder that is not an upload")
	}
}

func TestRevoke(t *testing.T) {
	a := setup(t)
	f := a.ready(1)
	if err := a.store.Revoke(t.Context(), f.id); err != nil {
		t.Fatal(err)
	}
	a.erased(f)
	for _, id := range []string{f.id, "../..", ""} {
		if a.store.Revoke(context.Background(), id) == nil {
			t.Errorf("revoke %q should fail", id)
		}
	}
}

func TestBadInput(t *testing.T) {
	a := setup(t)
	f := file{access: randomToken(32), del: randomToken(32)}
	for name, b := range map[string][]byte{
		"negative size": body(f, -1, 1, 3600), "no downloads": body(f, 1, 0, 3600), "many downloads": body(f, 1, 1001, 3600),
		"short life": body(f, 1, 1, 59), "long life": body(f, 1, 1, 604801), "not json": []byte("{"),
		"extra field": []byte(`{"filename":"x"}`), "huge": bytes.Repeat([]byte("a"), 20<<10),
	} {
		if code, _ := a.call("POST", "/uploads", "", b); code != 400 {
			t.Errorf("%s: got %d", name, code)
		}
	}
	a.want(413, "POST", "/uploads", "", body(f, 1<<30+1, 1, 3600))
	u := a.create(5, 1)
	for _, n := range []int{0, 5 + chunkOverhead - 1, 5 + chunkOverhead + 1} {
		a.want(400, "PUT", "/uploads/"+u.id+"/chunks/0", u.upload, make([]byte, n))
	}
	for _, n := range []string{"-1", "1", "x"} {
		a.want(400, "PUT", "/uploads/"+u.id+"/chunks/"+n, u.upload, make([]byte, 5+chunkOverhead))
	}
	a.want(404, "GET", "/files/..%2f..%2fetc", f.access, nil)
}

func TestLimits(t *testing.T) {
	a := setup(t)
	f := file{access: randomToken(32), del: randomToken(32)}
	a.create(60<<20, 1) // reserved before a byte arrives
	a.want(507, "POST", "/uploads", "", body(f, 60<<20, 1, 3600))
	a.srv.cfg.UploadsEnabled = false
	a.want(503, "POST", "/uploads", "", body(f, 1, 1, 3600))
	a.srv.cfg.UploadsEnabled, a.srv.cfg.CreatesPerHour = true, 1
	a.want(429, "POST", "/uploads", "", body(f, 1, 1, 3600))
}

func TestClientAddress(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "[2001:db8:1:2:3::4]:99"
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	if got := (&Server{}).client(r); got != "2001:db8:1:2::/64" {
		t.Errorf("direct: %s", got)
	}
	if got := (&Server{cfg: Config{BehindProxy: true}}).client(r); got != "203.0.113.9" {
		t.Errorf("proxied: %s", got)
	}
}

func TestPagesAndQuietLogs(t *testing.T) {
	a := setup(t)
	f := a.ready(1)
	for path, code := range map[string]int{"/": 200, "/" + f.id: 200, "/d/" + f.id: 200, "/report": 200, "/healthz": 204,
		"/assets/upload.js": 200, "/assets/qwa.css": 200, "/favicon.ico": 404, "/download.html": 404} {
		res, err := http.Get(a.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != code {
			t.Errorf("%s: got %d, want %d", path, res.StatusCode, code)
		}
		if !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: no content security policy", path)
		}
	}
	a.want(200, "GET", "/files/"+f.id, f.access, nil)
	a.store.db.Close() // force a server error
	a.want(500, "GET", "/files/"+f.id, f.access, nil)
	logs := a.logs.String()
	if !strings.Contains(logs, "request failed") {
		t.Error("failure was not logged")
	}
	for _, secret := range []string{f.id, f.access, "127.0.0.1"} {
		if strings.Contains(logs, secret) {
			t.Errorf("log contains %q", secret)
		}
	}
}

func (a *app) report(code int, id, reason, details string) {
	a.Helper()
	b, _ := json.Marshal(map[string]string{"id": id, "reason": reason, "details": details})
	a.want(code, "POST", "/reports", "", b)
}

func (a *app) reports() []Report {
	a.Helper()
	r, err := a.store.Reports(a.Context(), 100)
	if err != nil {
		a.Fatal(err)
	}
	return r
}

func TestReports(t *testing.T) {
	a := setup(t)
	f := a.ready(1)
	key := randomToken(32)
	a.report(202, f.id, "malware", "see https://up.qwa.lol/"+f.id+"#"+key)
	a.report(202, randomToken(16), "malware", "") // same answer for an ID that does not exist
	a.report(202, f.id, "child_abuse", strings.Repeat("é", 1000))
	got := a.reports()
	if len(got) != 2 || got[0].Reason != "child_abuse" || got[0].Size == nil {
		t.Fatalf("unexpected reports: %+v", got)
	}
	if strings.Contains(got[1].Details, key) || !strings.Contains(got[1].Details, f.id) {
		t.Errorf("key was not removed: %q", got[1].Details)
	}
	a.report(400, f.id, "nonsense", "")
	a.report(400, "x", "other", "")
	a.report(400, f.id, "other", strings.Repeat("a", 1001))
	for range reportsPerFile + 5 {
		a.report(202, f.id, "other", "")
	}
	if n := len(a.reports()); n != reportsPerFile {
		t.Errorf("%d reports for one file, want %d", n, reportsPerFile)
	}
	a.exec(`UPDATE reports SET created_at = now() - interval '31 days'`)
	a.cleanup()
	if n := len(a.reports()); n != 0 {
		t.Errorf("%d old reports kept", n)
	}
	a.srv.cfg.ReportsPerHour = 1
	a.report(429, f.id, "other", "")
}

func TestAdmin(t *testing.T) {
	a := setup(t)
	f := a.ready(1)
	a.report(202, f.id, "other", `<script>alert(1)</script>`)
	a.report(202, f.id, "malware", "")
	const password = "correct-horse-battery-staple"
	h := a.srv.AdminHandler(password)
	do := func(method, path, form string, edit func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost:8099"+path, strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.SetBasicAuth("admin", password)
		if edit != nil {
			edit(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for name, c := range map[string]struct {
		code int
		edit func(*http.Request)
	}{
		"no password":    {401, func(r *http.Request) { r.Header.Del("Authorization") }},
		"wrong password": {401, func(r *http.Request) { r.SetBasicAuth("admin", "nope") }},
		"other host":     {403, func(r *http.Request) { r.Host = "up.qwa.lol" }},
		"other site":     {403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
	} {
		if w := do("POST", "/delete", "id="+f.id, c.edit); w.Code != c.code {
			t.Errorf("%s: got %d, want %d", name, w.Code, c.code)
		}
	}
	a.want(200, "GET", "/files/"+f.id, f.access, nil) // none of those deleted it

	a.cleanup()
	page := do("GET", "/", "", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), f.id) || strings.Contains(page.Body.String(), "<script>") {
		t.Fatalf("admin page: %d\n%s", page.Code, page.Body)
	}
	for path, code := range map[string]int{"/up.css": 200, "/fonts/ibm-plex-sans-latin-400-normal.woff2": 200, "/fonts/..%2fqwa.css": 400, "/fonts/none": 404} {
		if w := do("GET", path, "", nil); w.Code != code {
			t.Errorf("GET %s: got %d, want %d", path, w.Code, code)
		}
	}
	do("POST", "/dismiss", "report=1", nil)
	if n := len(a.reports()); n != 1 {
		t.Errorf("%d reports after dismissing one, want 1", n)
	}

	do("POST", "/pause", "paused=true", nil)
	a.want(503, "POST", "/uploads", "", body(f, 1, 1, 3600))
	a.want(200, "GET", "/files/"+f.id, f.access, nil) // existing links still work
	do("POST", "/pause", "paused=false", nil)
	a.create(1, 1)

	w := do("POST", "/delete", "id=https%3A%2F%2Fup.qwa.lol%2F"+f.id+"%23key", nil)
	if w.Header().Get("Location") != "/?note=deleted" {
		t.Errorf("delete by link: %s", w.Header().Get("Location"))
	}
	a.erased(f)
	if r := a.reports(); len(r) != 1 || r[0].Size != nil {
		t.Errorf("report should remain and show the file has gone: %+v", r)
	}
	if w := do("POST", "/delete", "id="+f.id, nil); w.Header().Get("Location") != "/?note=gone" {
		t.Errorf("deleting twice: %s", w.Header().Get("Location"))
	}
	if strings.Contains(a.logs.String(), f.id) || strings.Contains(a.logs.String(), password) {
		t.Error("log contains a file ID or the password")
	}
}

type inbox struct {
	mu   sync.Mutex
	got  []string // "title|body|priority"
	code int
}

func (b *inbox) take() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	got := b.got
	b.got = nil
	return got
}

func TestAlerts(t *testing.T) {
	a := setup(t)
	box := &inbox{code: 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		box.mu.Lock()
		defer box.mu.Unlock()
		if box.code == 200 {
			box.got = append(box.got, r.Header.Get("Title")+"|"+string(b)+"|"+r.Header.Get("Priority"))
		}
		w.WriteHeader(box.code)
	}))
	defer srv.Close()
	for _, bad := range []string{"", "ntfy", "http://example.com/x", "ftp://example.com"} {
		if _, err := newAlerter(a.store, bad); err == nil {
			t.Errorf("accepted address %q", bad)
		}
	}
	al, err := newAlerter(a.store, srv.URL+"/secret-topic")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	expect := func(step string, want ...string) {
		t.Helper()
		a.store.cleanedAt.Store(now.Unix())
		al.check(t.Context(), now)
		if got := box.take(); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", step, got, want)
		}
	}
	expect("nothing to say")

	f := a.ready(1)
	a.report(202, f.id, "malware", "private words")
	a.report(202, f.id, "other", "")
	box.code = 500
	expect("receiver down")
	if !al.failing.Load() {
		t.Error("failure not noticed")
	}
	box.code = 200
	al2, _ := newAlerter(a.store, srv.URL) // a restart must not lose or repeat them
	al = al2
	expect("retry after restart", "PrivateUpload: 2 new reports|Open the admin page to review.|")
	expect("no repeat")
	a.report(202, f.id, "other", "")
	now = now.Add(6 * time.Minute)
	expect("ordinary reports wait")
	a.report(202, f.id, "child_abuse", "")
	expect("urgent ones do not", "PrivateUpload: 2 new reports|1 urgent. Open the admin page to review now.|urgent")
	a.report(202, f.id, "child_abuse", "")
	expect("but cannot flood")

	now = now.Add(time.Hour)
	a.exec(`UPDATE reports SET alerted = true`)
	a.store.maxTotal = 1000
	a.exec(`UPDATE uploads SET size = 772, chunks = 1`)
	full := "PrivateUpload: problem with storage|Upload storage is 80% full. At 100%, new uploads are refused.|urgent"
	expect("storage", full)
	a.exec(`UPDATE uploads SET size = 722`)
	expect("no flapping")
	now = now.Add(25 * time.Hour)
	expect("daily reminder", strings.Replace(full, "80%", "75%", 1))
	a.exec(`UPDATE uploads SET size = 100`)
	expect("storage cleared", "PrivateUpload: storage is fine again|The earlier problem has cleared.|")

	a.store.cleanedAt.Store(now.Add(-6 * time.Minute).Unix())
	al.started = now.Add(-time.Hour)
	al.check(t.Context(), now)
	if got := box.take(); len(got) != 1 || !strings.Contains(got[0], "problem with cleanup") {
		t.Errorf("cleanup: %q", got)
	}
	expect("cleanup cleared", "PrivateUpload: cleanup is fine again|The earlier problem has cleared.|")

	broken, err := pgxpool.New(t.Context(), "postgres://x:x@127.0.0.1:1/x")
	if err != nil {
		t.Fatal(err)
	}
	defer broken.Close()
	working := a.store.db
	a.store.db = broken
	expect("one database failure")
	expect("two", "PrivateUpload: problem with database|The database can't be reached, so uploads and downloads are failing.|urgent")
	a.store.db = working
	expect("database back", "PrivateUpload: database is fine again|The earlier problem has cleared.|")

	for _, secret := range []string{f.id, "private words", "secret-topic"} {
		if strings.Contains(a.logs.String(), secret) {
			t.Errorf("log contains %q", secret)
		}
	}
}

func TestMetrics(t *testing.T) {
	a := setup(t)
	f := a.ready(1)
	a.report(202, f.id, "other", "")
	h := a.srv.AdminHandler("correct-horse-battery-staple")
	get := func(password string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost/metrics", nil)
		r.SetBasicAuth("x", password)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := get("nope"); w.Code != 401 {
		t.Errorf("wrong password: got %d", w.Code)
	}
	body := get("correct-horse-battery-staple").Body.String()
	for _, want := range []string{"privateupload_database_up 1\n", "privateupload_files 1\n", "privateupload_reports 1\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	if strings.Contains(body, f.id) || strings.Contains(body, "{") {
		t.Error("metrics should hold totals only")
	}
}
