package main

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/pgkit/pgtest"
)

// setRequired fills the settings loadConfig insists on, so a test can vary the others.
func setRequired(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"ANO_INSTANCE": "https://bolha.example", "ANO_BASE_URL": "https://ano.example",
		"ANO_SECRET": strings.Repeat("s", 32), "ANO_CLIENT_ID": "id", "ANO_CLIENT_SECRET": "secret",
		"ANO_DB_PASSWORD": "pw",
	} {
		t.Setenv(k, v)
	}
}

// fakeSource stands in for the instance's database.
type fakeSource struct {
	mu       sync.Mutex
	accounts map[string]account
	builds   int
	lookups  int
	fail     error
	delay    time.Duration
}

func (f *fakeSource) account(_ context.Context, name string) (account, error) {
	f.mu.Lock()
	f.lookups++
	f.mu.Unlock()
	f.mu.Lock()
	a, ok := f.accounts[strings.ToLower(name)]
	f.mu.Unlock()
	if !ok {
		return a, errNoAccount
	}
	return a, nil
}

func (f *fakeSource) build(_ context.Context, a account, year int, now time.Time) (report, error) {
	time.Sleep(f.delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.builds++
	if f.fail != nil {
		return report{}, f.fail
	}
	var autoDelete int64
	if a.Username == "guto" {
		autoDelete = 14
	}
	return report{Year: year, Generated: now, Open: true, AutoDelete: autoDelete, Posts: 731, FavsReceived: 4912, BoostsReceived: 195, NewFollowers: 715, NewFollowing: 280,
		TopFav:    &post{ID: 1, URL: "https://bolha.example/@" + a.Username + "/1", Text: "<b>hello</b> world", Favs: 312, Boosts: 141, Date: now, Open: true},
		TopBoost:  &post{ID: 2, URL: "https://bolha.example/@" + a.Username + "/2", Warning: "spoiler here", Favs: 10, Boosts: 208, Date: now},
		TopLocal:  &person{Acct: "maria", Name: "Maria Secret", URL: "https://bolha.example/@maria", Favs: 94, Boosts: 31, Mentions: 48},
		TopRemote: &person{Acct: "joao@else.example", Name: "João", URL: "https://else.example/@joao", Favs: 61},
		FirstPost: &post{ID: 3, URL: "https://bolha.example/@" + a.Username + "/3", Text: "Feliz ano novo, bolha!", Favs: 25, Boosts: 4, Date: now},
		Hashtag:   &count{Name: "bolha", Count: 40}, BusiestMonth: &count{Name: "3", Count: 99},
		BusiestDay: &count{Name: "2026-03-14", Count: 23}, Hashtags: []count{{Name: "bolha", Count: 40}, {Name: "linux", Count: 12}},
		Talkers: []person{{Acct: "maria", Name: "Maria Secret", Mentions: 48}, {Acct: "joao@else.example", Name: "João", Mentions: 7}},
	}, nil
}

// testApp: the real routes and templates; the signed-in user comes from the X-Test-User
// header (sign-in itself is goweb's, tested there).
func testApp(t *testing.T, family string) (*httptest.Server, *fakeSource) {
	t.Helper()
	return testAppWith(t, family, nil)
}

// testStore: a fresh store for one test, on SQLite or, with GOWEB_TEST_BACKEND=postgres (CI
// runs both), on a throwaway PostgreSQL database.
func testStore(t *testing.T) *store {
	t.Helper()
	file := filepath.Join(t.TempDir(), "ano.db")
	var st *store
	var err error
	if os.Getenv(pgtest.BackendEnv) == "postgres" {
		st, err = openPostgres(pgtest.DSN(t), file)
	} else {
		st, err = openStore(file)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// testAppWith: testApp with settings changed by mod.
func testAppWith(t *testing.T, family string, mod func(*config)) (*httptest.Server, *fakeSource) {
	t.Helper()
	ts, src, _ := testAppOn(t, testStore(t), family, mod)
	return ts, src
}

// testAppOn: testAppWith on a given store, so a test can put two replicas on one.
func testAppOn(t *testing.T, st *store, family string, mod func(*config)) (*httptest.Server, *fakeSource, *server) {
	t.Helper()
	tmpl, err := parseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{accounts: map[string]account{
		"guto":  {ID: 42, Username: "guto", Created: time.Date(2023, 5, 1, 0, 0, 0, 0, time.UTC)},
		"other": {ID: 43, Username: "other", Created: time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)},
	}}
	cfg := config{listen: ":0", lang: "en", family: family, instance: "https://bolha.example", baseURL: "https://ano.example"}
	if mod != nil {
		mod(&cfg)
	}
	s, err := newServer(cfg, tmpl, src, st)
	if err != nil {
		t.Fatal(err)
	}
	s.user = func(r *http.Request) (string, bool) {
		u := r.Header.Get("X-Test-User")
		return u, u != ""
	}
	s.now = func() time.Time { return testNow }
	ts := httptest.NewServer(s.routes())
	t.Cleanup(ts.Close)
	return ts, src, s
}

var testNow = time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

func post_(t *testing.T, target string, form url.Values, header ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("POST", target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func TestSignedOutSeesSignIn(t *testing.T) {
	ts := testServer(t)
	res, body := get(t, ts.URL+"/")
	if res.StatusCode != 200 || !strings.Contains(body, `href="/login?next=/"`) || !strings.Contains(body, "Sign in with bolha.example") {
		t.Fatalf("signed out: %d", res.StatusCode)
	}
	if r := post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}); r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/login?next=/" {
		t.Fatalf("generate signed out: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
}

func TestGenerateThreeTimesADay(t *testing.T) {
	ts, src := testApp(t, "bolha")
	_, body := get(t, ts.URL+"/", "X-Test-User", "guto")
	if !strings.Contains(body, "Make my 2026") || !strings.Contains(body, `href="/?y=2023"`) || strings.Contains(body, `href="/?y=2022"`) {
		t.Fatal("before the report: no button, or wrong years")
	}
	r := post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/?y=2026" || src.builds != 1 {
		t.Fatalf("generate: %d %s, %d builds", r.StatusCode, r.Header.Get("Location"), src.builds)
	}
	_, body = get(t, ts.URL+"/?y=2026", "X-Test-User", "guto")
	for _, want := range []string{"715", "4,912", "312", "&lt;b&gt;hello&lt;/b&gt;", "Content warning: spoiler here", "Maria Secret", "@joao@else.example", "#bolha", "March", "2 more time(s) today", ">Make it again<"} {
		if !strings.Contains(body, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if strings.Contains(body, "spoiler here</blockquote>") {
		t.Error("warned post shown")
	}
	// Three a day, then no more until tomorrow.
	for range 3 {
		post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	}
	if src.builds != 3 {
		t.Fatalf("%d builds on one day, want 3", src.builds)
	}
	_, body = get(t, ts.URL+"/?y=2026", "X-Test-User", "guto")
	if strings.Contains(body, ">Make it again<") || !strings.Contains(body, "you can make it again tomorrow") {
		t.Error("a fourth build offered on the same day")
	}
	// Each year counts on its own.
	post_(t, ts.URL+"/generate", url.Values{"y": {"2025"}}, "X-Test-User", "guto")
	if src.builds != 4 {
		t.Fatalf("another year: %d builds", src.builds)
	}
}

func TestRefreshOnAnotherDay(t *testing.T) {
	ts, src := testApp(t, "bolha")
	for range 3 {
		post_(t, ts.URL+"/generate", url.Values{"y": {"2025"}}, "X-Test-User", "guto")
	}
	testNow = testNow.Add(24 * time.Hour)
	defer func() { testNow = testNow.Add(-24 * time.Hour) }()
	_, body := get(t, ts.URL+"/?y=2025", "X-Test-User", "guto")
	if !strings.Contains(body, ">Make it again<") || !strings.Contains(body, "3 more time(s)") {
		t.Fatal("the count didn't start over the next day")
	}
	post_(t, ts.URL+"/generate", url.Values{"y": {"2025"}}, "X-Test-User", "guto")
	if src.builds != 4 {
		t.Fatalf("builds %d", src.builds)
	}
}

// Shared text: the person's own numbers, never who interacted with them.
func TestShareKeepsOthersOut(t *testing.T) {
	ts, _ := testApp(t, "bolha")
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	_, body := get(t, ts.URL+"/", "X-Test-User", "guto")
	i := strings.Index(body, `href="https://bolha.example/share?`)
	if i < 0 {
		t.Fatal("no share link")
	}
	link := body[i : i+strings.Index(body[i:], `" `)]
	link = html.UnescapeString(link)
	u, err := url.Parse(strings.TrimPrefix(link, `href="`))
	if err != nil {
		t.Fatal(err)
	}
	text := u.Query().Get("text")
	if !strings.Contains(text, "715 new followers") || !strings.Contains(text, "https://ano.example") {
		t.Fatalf("share text %q", text)
	}
	for _, other := range []string{"maria", "Maria", "joao"} {
		if strings.Contains(text, other) {
			t.Errorf("share text names %q", other)
		}
	}
}

func TestYearsAndAccounts(t *testing.T) {
	ts, _ := testApp(t, "bolha")
	for _, y := range []string{"2021", "2027", "abc"} {
		if res, _ := get(t, ts.URL+"/?y="+y, "X-Test-User", "guto"); res.StatusCode != 404 {
			t.Errorf("?y=%s: %d", y, res.StatusCode)
		}
		if r := post_(t, ts.URL+"/generate", url.Values{"y": {y}}, "X-Test-User", "guto"); r.StatusCode != 400 {
			t.Errorf("generate %s: %d", y, r.StatusCode)
		}
	}
	if res, _ := get(t, ts.URL+"/", "X-Test-User", "someone@else.example"); res.StatusCode != 403 {
		t.Errorf("remote account: %d", res.StatusCode)
	}
	if res, _ := get(t, ts.URL+"/", "X-Test-User", "ghost"); res.StatusCode != 403 {
		t.Errorf("unknown account: %d", res.StatusCode)
	}
}

func TestBuildErrorShowsNoDetail(t *testing.T) {
	ts, src := testApp(t, "bolha")
	src.fail = errors.New("pq: secret table detail")
	req, _ := http.NewRequest("POST", ts.URL+"/generate", strings.NewReader("y=2026"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Test-User", "guto")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 503 || strings.Contains(string(body), "secret") {
		t.Fatalf("build error: %d %q", res.StatusCode, body)
	}
}

func TestForget(t *testing.T) {
	ts, src := testApp(t, "bolha")
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	if r := post_(t, ts.URL+"/forget", nil, "X-Test-User", "guto"); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("forget: %d", r.StatusCode)
	}
	_, body := get(t, ts.URL+"/?forgot=1", "X-Test-User", "guto")
	if strings.Contains(body, "715") || !strings.Contains(body, "were deleted") || !strings.Contains(body, "Make my 2026") {
		t.Fatal("report still there after forget, or no way to make it again")
	}
	// Deleting doesn't buy more builds on the same day.
	for range 4 {
		post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
		post_(t, ts.URL+"/forget", nil, "X-Test-User", "guto")
	}
	if src.builds != 3 {
		t.Fatalf("forget then generate: %d builds, want 3", src.builds)
	}
	_, body = get(t, ts.URL+"/?y=2026", "X-Test-User", "guto")
	if !strings.Contains(body, "make it again tomorrow") {
		t.Fatal("no word about tomorrow after three")
	}
}

// One person's report is never shown to another.
func TestReportsArePerAccount(t *testing.T) {
	ts, _ := testApp(t, "bolha")
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	_, body := get(t, ts.URL+"/?y=2026", "X-Test-User", "other")
	if strings.Contains(body, "715") || strings.Contains(body, "Maria Secret") || !strings.Contains(body, "Make my 2026") {
		t.Fatal("another account sees guto's report")
	}
}

// Opening a page again doesn't look the account up in the instance's database again.
func TestAccountLookupIsRemembered(t *testing.T) {
	ts, src := testApp(t, "bolha")
	for range 3 {
		get(t, ts.URL+"/", "X-Test-User", "Guto")
	}
	if src.lookups != 1 {
		t.Fatalf("%d lookups for three views", src.lookups)
	}
}

// An account suspended after signing in can't make a report: /generate asks the database
// again instead of trusting the remembered answer.
func TestSuspendedCantGenerate(t *testing.T) {
	ts, src := testApp(t, "bolha")
	get(t, ts.URL+"/", "X-Test-User", "guto")
	src.mu.Lock()
	delete(src.accounts, "guto")
	src.mu.Unlock()
	if r := post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("suspended account made a report: %d", r.StatusCode)
	}
	if src.builds != 0 {
		t.Fatalf("%d builds", src.builds)
	}
}

// Several requests at once from one person make one report.
func TestGenerateConcurrent(t *testing.T) {
	ts, src := testApp(t, "bolha")
	src.delay = 200 * time.Millisecond
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto") })
	}
	wg.Wait()
	if src.builds != 1 {
		t.Fatalf("%d builds for five requests at once", src.builds)
	}
}

func TestBusy(t *testing.T) {
	ts, src := testApp(t, "bolha")
	src.fail = errBusy
	if r := post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto"); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("busy: %d", r.StatusCode)
	}
}

// The report page also keeps the CSP: nothing inline.
func TestReportHasNothingInline(t *testing.T) {
	ts, _ := testApp(t, "bolha")
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	for _, lang := range []string{"en", "pt"} {
		_, body := get(t, ts.URL+"/?lang="+lang, "X-Test-User", "guto")
		for _, bad := range []string{"<script>", "<style", " style=", " onclick=", "%!"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s report has %q", lang, bad)
			}
		}
	}
}

// An account that deletes its old posts says so beside the post count, explained.
func TestAutoDeleteShows(t *testing.T) {
	ts, src := testApp(t, "bolha")
	src.mu.Lock()
	src.accounts["maria"] = account{ID: 2, Username: "maria", Created: src.accounts["guto"].Created}
	src.mu.Unlock()
	for _, u := range []string{"guto", "maria"} {
		post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", u)
	}
	_, body := get(t, ts.URL+"/?lang=pt", "X-Test-User", "guto")
	if !strings.Contains(body, "limpeza automática") || !strings.Contains(body, "mais de 14 dias") {
		t.Errorf("guto's report has no auto-delete note")
	}
	_, body = get(t, ts.URL+"/?lang=en", "X-Test-User", "maria")
	if strings.Contains(body, "auto-delete") {
		t.Errorf("maria's report says auto-delete")
	}
}

func TestNum(t *testing.T) {
	for _, c := range []struct {
		lang string
		n    int64
		want string
	}{{"pt", 4912, "4.912"}, {"en", 4912, "4,912"}, {"pt", 715, "715"}, {"en", 1234567, "1,234,567"}, {"pt", -1000, "-1.000"}} {
		if got := num(c.lang, c.n); got != c.want {
			t.Errorf("num(%s, %d) = %q", c.lang, c.n, got)
		}
	}
}

func TestExcerpt(t *testing.T) {
	if got := excerpt("a  b\n\nc", 10); got != "a b c" {
		t.Errorf("%q", got)
	}
	long := strings.Repeat("palavra ", 60)
	got := excerpt(long, 280)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) > 281 || strings.HasSuffix(got, " …") {
		t.Errorf("long: %q", got)
	}
}

func TestYearBounds(t *testing.T) {
	loID, hiID, lo, hi := yearBounds(2026)
	if lo != "2026-01-01 03:00:00" || hi != "2027-01-01 03:00:00" {
		t.Fatalf("bounds %s %s", lo, hi)
	}
	from := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC).UnixMilli() << 16
	if loID != from || hiID <= loID {
		t.Fatalf("ids %d %d", loID, hiID)
	}
}

func TestUsernames(t *testing.T) {
	got := usernames(" @Kuma, status  Atualizacoes,,")
	if strings.Join(got, "|") != "kuma|status|atualizacoes" {
		t.Fatalf("%q", got)
	}
	if got := usernames(""); got == nil || len(got) != 0 {
		t.Fatalf("empty: %#v", got)
	}
}

func TestDisplayName(t *testing.T) {
	for _, c := range []struct{ name, acct, want string }{
		{"Riverfount :python: :linux:", "riverfount", "Riverfount"},
		{":blobcat:", "cat@else.example", "cat"},
		{"Isadora - The XMPP Lady®", "isadora@transverso.org", "Isadora - The XMPP Lady®"},
		{"time 10:30:00", "t", "time 10:30:00"},
	} {
		if got := displayName(person{Name: c.name, Acct: c.acct}); got != c.want {
			t.Errorf("%q: %q, want %q", c.name, got, c.want)
		}
	}
}
