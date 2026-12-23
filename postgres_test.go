package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/pgkit/pgtest"
)

// The tests that need a server run where GOWEB_TEST_POSTGRES points at one (CI does).

// oldFile is a SQLite store as 0.10 left it: a report, a deleted one, a public page, counts.
func oldFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ano.db")
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	big := int64(108336787171335042) // Mastodon's ids don't fit in 32 bits, nor in a float
	must(st.put(big, report{Year: 2025, Generated: testNow, Posts: 7, FirstPost: &post{Text: "ação \u0000 🎉 'x'"}}))
	must(st.put(big, report{Year: 2026, Generated: testNow, Posts: 9}))
	must(st.put(43, report{Year: 2026, Generated: testNow}))
	must(st.forget(43))
	must(st.setPublic(big, 2025, "Guto", true, testNow))
	must(st.noteBuild(big, 2026, testNow, 2))
	must(st.Close())
	return path
}

func TestImportFromSQLite(t *testing.T) {
	dsn, path := pgtest.DSN(t), oldFile(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stores := make([]*store, 2)
	var wg sync.WaitGroup // two replicas starting together copy it once
	for i := range stores {
		wg.Go(func() {
			st, err := openPostgres(dsn, path)
			if err != nil {
				t.Error(err)
				return
			}
			stores[i] = st
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	defer stores[0].Close()
	defer stores[1].Close()
	st, big := stores[1], int64(108336787171335042)
	if r, ok, err := st.get(big, 2025); err != nil || !ok || r.Posts != 7 || r.FirstPost.Text != "ação \u0000 🎉 'x'" {
		t.Errorf("2025: %+v %v %v", r, ok, err)
	}
	if _, ok, err := st.get(43, 2026); ok || err != nil {
		t.Errorf("a deleted report came back: %v %v", ok, err)
	}
	if n, err := st.buildsOn(43, 2026, testNow); n != 1 || err != nil {
		t.Errorf("deleting bought a build: %d %v", n, err)
	}
	if n, err := st.buildsOn(big, 2026, testNow); n != 2 || err != nil {
		t.Errorf("builds: %d %v", n, err)
	}
	if id, ys, err := st.publicByName("GUTO"); id != big || fmt.Sprint(ys) != "[2025]" || err != nil {
		t.Errorf("public: %d %v %v", id, ys, err)
	}
	if err := stores[0].forget(big); err != nil { // a later start must not bring it back
		t.Fatal(err)
	}
	again, err := openPostgres(dsn, path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, ok, _ := again.get(big, 2025); ok {
		t.Error("a second start brought a deleted report back")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("the import changed the SQLite file, the way back")
	}
}

func TestImportRefusesAFullDatabase(t *testing.T) {
	dsn := pgtest.DSN(t)
	st, err := openPostgres(dsn, filepath.Join(t.TempDir(), "none.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.noteBuild(1, 2026, testNow, 1); err != nil { // the last table copied
		t.Fatal(err)
	}
	path := oldFile(t)
	for range 2 {
		if s, err := openPostgres(dsn, path); err == nil {
			s.Close()
			t.Fatal("imported over existing rows")
		}
	}
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM reports`).Scan(&n); err != nil || n != 0 {
		t.Errorf("a refused import left %d reports (%v)", n, err)
	}
}

// The card is sent to one replica and the instance sends the person back to the other.
func TestCardAcrossReplicas(t *testing.T) {
	st := testStore(t)
	inst := newFakeInstance(t)
	mod := func(c *config) {
		c.instance, c.postClientID, c.postClientSecret, c.secret = inst.srv.URL, "post-id", "post-secret", strings.Repeat("s", 32)
	}
	a, _, sa := testAppOn(t, st, "bolha", mod)
	b, _, sb := testAppOn(t, st, "bolha", mod)
	post_(t, a.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	img := cardPNG(t, cardW, cardH)
	send := func() url.Values {
		t.Helper()
		code, to := sendCard(t, a, "guto", "unlisted", img)
		u, err := url.Parse(to)
		if code != http.StatusOK || err != nil {
			t.Fatalf("%d %v", code, err)
		}
		inst.mu.Lock()
		inst.challenge = u.Query().Get("code_challenge")
		inst.mu.Unlock()
		return u.Query()
	}
	first := send()
	q := send() // a second click takes the first one's place
	var rows int
	var who, id string
	var data []byte
	if err := st.db.QueryRow(`SELECT count(*) FROM pending`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("%d cards waiting (%v), want 1", rows, err)
	}
	if err := st.db.QueryRow(`SELECT who, id, data FROM pending`).Scan(&who, &id, &data); err != nil {
		t.Fatal(err)
	}
	for name, never := range map[string][]byte{"image": img[:24], "username": []byte("guto"), "text": []byte("731"), "state": []byte(q.Get("state"))} {
		if bytes.Contains(data, never) || strings.Contains(who+id, string(never)) {
			t.Errorf("the %s can be read in the database", name)
		}
	}
	if res := callback(t, b, "guto", url.Values{"state": {first.Get("state")}, "code": {"good"}}); !strings.Contains(res.Header.Get("Location"), "card=expired") {
		t.Errorf("the replaced click: %s", res.Header.Get("Location"))
	}
	if res := callback(t, b, "guto", url.Values{"state": {q.Get("state")}, "code": {"good"}}); res.Header.Get("Location") != inst.srv.URL+"/@guto/123" {
		t.Fatalf("posted by the other replica: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if err := st.db.QueryRow(`SELECT count(*) FROM pending`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d cards left (%v)", rows, err)
	}

	// two callbacks at once: one gets it
	p := pendingPost{user: "guto", image: img, expires: testNow.Add(pendingTTL)}
	if full, err := sa.keepPending("st", p); full || err != nil {
		t.Fatal(full, err)
	}
	var wg sync.WaitGroup
	got := make([]bool, 8)
	for i := range got {
		wg.Go(func() { _, got[i] = []*server{sa, sb}[i%2].takePending("st") })
	}
	wg.Wait()
	if n := strings.Count(fmt.Sprint(got), "true"); n != 1 {
		t.Errorf("taken %d times", n)
	}

	// late, and the ceiling
	if _, err := sa.keepPending("late", p); err != nil {
		t.Fatal(err)
	}
	sb.now = func() time.Time { return testNow.Add(pendingTTL) }
	if _, ok := sb.takePending("late"); ok {
		t.Error("taken after it expired")
	}
	p.image = make([]byte, maxPending*2/3)
	for i, want := range []bool{false, true} {
		p.user = fmt.Sprint("someone", i)
		if full, err := sa.keepPending(p.user, p); full != want || err != nil {
			t.Errorf("card %d: full %v, %v", i, full, err)
		}
	}
}

func TestOneBuildAtATimeAcrossReplicas(t *testing.T) {
	st := testStore(t)
	done, ok, err := st.startBuild(42, 2026, testNow)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, ok, err := st.startBuild(42, 2026, testNow); ok || err != nil {
		t.Errorf("a second one at once: %v %v", ok, err)
	}
	other, ok, err := st.startBuild(42, 2025, testNow)
	if !ok || err != nil {
		t.Errorf("another year: %v %v", ok, err)
	} else {
		other()
	}
	// a replica that died: its place opens after buildTTL, and its late end frees nobody else's
	again, ok, err := st.startBuild(42, 2026, testNow.Add(buildTTL))
	if !ok || err != nil {
		t.Fatalf("after a dead replica: %v %v", ok, err)
	}
	done()
	if _, ok, _ := st.startBuild(42, 2026, testNow.Add(buildTTL)); ok {
		t.Error("the dead one's end freed the new one's place")
	}
	again()
	if _, ok, _ := st.startBuild(42, 2026, testNow.Add(buildTTL)); !ok {
		t.Error("not freed at the end")
	}

	// many clicks on two replicas never pass the day's limit
	a, _, _ := testAppOn(t, st, "bolha", nil)
	b, _, _ := testAppOn(t, st, "bolha", nil)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			post_(t, []string{a.URL, b.URL}[i%2]+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "other")
		})
	}
	wg.Wait()
	if n, err := st.buildsOn(43, 2026, testNow); err != nil || n < 1 || n > buildsPerDay {
		t.Errorf("%d builds, at most %d (%v)", n, buildsPerDay, err)
	}
}

func TestStoreSettings(t *testing.T) {
	if u, err := storeURL(); u != "" || err != nil {
		t.Fatalf("without ANO_STORE_HOST: %q %v", u, err)
	}
	t.Setenv("ANO_STORE_HOST", "db.example")
	if _, err := storeURL(); err == nil || !strings.Contains(err.Error(), "ANO_STORE_PASSWORD") {
		t.Errorf("no password: %v", err)
	}
	t.Setenv("ANO_STORE_PASSWORD", "p@ss/w?rd")
	t.Setenv("ANO_STORE_SSLMODE", "verify-full")
	t.Setenv("ANO_STORE_SSLROOTCERT", "/ca/db.pem")
	u, err := storeURL()
	if err != nil {
		t.Fatal(err)
	}
	p, err := url.Parse(u)
	if err != nil || p.Host != "db.example:5432" || p.Path != "/ano" || p.Query().Get("sslmode") != "verify-full" || p.Query().Get("sslrootcert") != "/ca/db.pem" {
		t.Fatalf("%v %v", p.Redacted(), err)
	}
	if pw, _ := p.User.Password(); pw != "p@ss/w?rd" {
		t.Error("the password did not survive the URL")
	}
}
