package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// The report queries against PostgreSQL with the schema of testdata/mastodon.sql, run as
// the user of docs/database.sql: the grants must be enough, and the privacy rules must
// hold. CI loads both files (.gitlab-ci.yml). Locally:
//
//	docker run -d --name ano-pg -e POSTGRES_PASSWORD=pg -e POSTGRES_DB=ano_test -p 55432:5432 postgres:17-alpine
//	psql ... -f testdata/mastodon.sql -f docs/database.sql -c "ALTER ROLE ano PASSWORD 'ano'"
//	ANO_TEST_DB_HOST=127.0.0.1 ANO_TEST_DB_PORT=55432 ANO_TEST_APP_PASSWORD=ano go test ./...
func testDB(t *testing.T) (admin *pgx.Conn, src *pgSource) {
	t.Helper()
	host := os.Getenv("ANO_TEST_DB_HOST")
	if host == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("ANO_TEST_DB_HOST not set in CI: the database tests must run there")
		}
		t.Skip("ANO_TEST_DB_HOST not set")
	}
	c := dbConfig{host: host, port: env("ANO_TEST_DB_PORT", "5432"), name: env("ANO_TEST_DB_NAME", "ano_test"),
		user: "postgres", password: env("ANO_TEST_DB_PASSWORD", "pg"), sslMode: "disable"}
	if !strings.HasSuffix(c.name, "_test") {
		t.Fatalf("refusing database %q: the name must end in _test", c.name)
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, "postgres://"+c.user+":"+c.password+"@"+host+":"+c.port+"/"+c.name+"?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close(ctx) })
	app := c
	app.user, app.password = "ano", os.Getenv("ANO_TEST_APP_PASSWORD")
	app.ignore = usernames("@Monitor, other")
	if app.password == "" {
		t.Fatal("ANO_TEST_APP_PASSWORD not set: the queries must run as the user of docs/database.sql")
	}
	src, err = openSource(ctx, app, "https://bolha.example")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(src.Close)
	return admin, src
}

// sid: a status id made at t, as Mastodon makes them.
func sid(t time.Time, seq int64) int64 { return t.UnixMilli()<<16 | seq }

func TestReportFromTheDatabase(t *testing.T) {
	admin, src := testDB(t)
	ctx := context.Background()
	utc := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	first := utc("2026-01-01 04:00") // 01:00 in São Paulo: the year's first post
	early := utc("2026-01-01 02:00") // 23:00 on Dec 31 in São Paulo: last year
	mar1, mar2 := utc("2026-03-10 12:00"), utc("2026-03-20 12:00")
	jun, apr, may := utc("2026-06-01 12:00"), utc("2026-04-01 12:00"), utc("2026-05-01 12:00")
	old := utc("2025-07-01 12:00")
	p1, p2, p3, p4, p5 := sid(mar1, 1), sid(mar2, 2), sid(jun, 3), sid(apr, 4), sid(may, 5)
	pFirst, pEarly, pOld, myBoost := sid(first, 6), sid(early, 7), sid(old, 8), sid(may, 9)
	other := sid(apr, 20)                    // someone else's post that I boosted
	late := sid(utc("2026-04-02 02:30"), 10) // 23:30 on Apr 1 in São Paulo: the same day as p4
	localOnly := sid(jun, 11)                // public but local-only: never featured, never a hashtag
	fixtures := []string{
		`TRUNCATE account_statuses_cleanup_policies, account_domain_blocks, accounts, users, statuses, status_stats, follows, favourites, mentions, blocks, mutes, statuses_tags, tags RESTART IDENTITY`,
		`INSERT INTO accounts (id, username, domain, display_name, url, created_at, actor_type, suspended_at, private_key) VALUES
			(1, 'guto', NULL, 'Guto', NULL, '2022-11-01', 'Person', NULL, 'SECRET KEY'),
			(2, 'maria', NULL, 'Maria', NULL, '2022-11-01', 'Person', NULL, NULL),
			(3, 'robot', NULL, '', NULL, '2022-11-01', 'Service', NULL, NULL),
			(4, 'muted', NULL, '', NULL, '2022-11-01', 'Person', NULL, NULL),
			(5, 'joao', 'else.example', 'João', 'https://else.example/@joao', '2022-11-01', 'Person', NULL, NULL),
			(6, 'blocked', 'else.example', '', 'https://else.example/@blocked', '2022-11-01', NULL, NULL, NULL),
			(7, 'gone', NULL, '', NULL, '2022-11-01', 'Person', '2026-02-01', NULL),
			(8, 'ana', 'far.example', 'Ana', 'javascript:alert(1)', '2022-11-01', 'Person', NULL, NULL),
			(10, 'spam', 'spam.example', '', 'https://spam.example/@spam', '2022-11-01', 'Person', NULL, NULL),
			(11, 'blocker', NULL, '', NULL, '2022-11-01', 'Person', NULL, NULL),
			(12, 'undo', 'undo.example', '', 'https://undo.example/@undo', '2022-11-01', 'Person', NULL, NULL),
			(13, 'monitor', NULL, '', NULL, '2022-11-01', 'Person', NULL, NULL)`,
		`INSERT INTO accounts (id, username, domain, created_at, silenced_at) VALUES (9, 'quiet', NULL, '2022-11-01', '2026-02-01')`,
		`INSERT INTO account_domain_blocks (account_id, domain) VALUES (1, 'spam.example')`,
		`INSERT INTO account_statuses_cleanup_policies (account_id, enabled, min_status_age) VALUES (1, true, 1209600), (2, false, 86400)`,
		`INSERT INTO statuses (id, account_id, text, spoiler_text, created_at, visibility, reblog_of_id, deleted_at) VALUES
			(` + i64(p1) + `, 1, 'the most liked  post', '', '` + ts(mar1) + `', 0, NULL, NULL),
			(` + i64(p2) + `, 1, 'hidden text', 'cw here', '` + ts(mar2) + `', 1, NULL, NULL),
			(` + i64(p3) + `, 1, 'followers only', '', '` + ts(jun) + `', 2, NULL, NULL),
			(` + i64(p4) + `, 1, 'a direct message', '', '` + ts(apr) + `', 3, NULL, NULL),
			(` + i64(p5) + `, 1, 'deleted', '', '` + ts(may) + `', 0, NULL, '2026-05-02'),
			(` + i64(pFirst) + `, 1, 'happy new year', '', '` + ts(first) + `', 0, NULL, NULL),
			(` + i64(late) + `, 1, 'late at night', '', '2026-04-02 02:30', 2, NULL, NULL),
			(` + i64(pEarly) + `, 1, 'still last year', '', '` + ts(early) + `', 0, NULL, NULL),
			(` + i64(pOld) + `, 1, 'last year', '', '` + ts(old) + `', 0, NULL, NULL),
			(` + i64(other) + `, 2, 'maria post', '', '` + ts(apr) + `', 0, NULL, NULL),
			(` + i64(myBoost) + `, 1, '', '', '` + ts(may) + `', 0, ` + i64(other) + `, NULL),
			(` + i64(sid(apr, 30)) + `, 5, 'joao boosts', '', '` + ts(apr) + `', 0, ` + i64(p1) + `, NULL),
			(` + i64(sid(apr, 31)) + `, 5, '@guto hi', '', '` + ts(apr) + `', 0, NULL, NULL),
			(` + i64(sid(apr, 32)) + `, 2, '@guto secret dm', '', '` + ts(apr) + `', 3, NULL, NULL),
			(` + i64(sid(apr, 33)) + `, 3, '@guto bot', '', '` + ts(apr) + `', 0, NULL, NULL),
			(` + i64(sid(apr, 34)) + `, 2, '@guto limited', '', '` + ts(apr) + `', 4, NULL, NULL),
			(` + i64(sid(apr, 40)) + `, 12, '', '', '` + ts(apr) + `', 0, ` + i64(p1) + `, '2026-04-02'),
			(` + i64(sid(apr, 41)) + `, 12, '', '', '` + ts(apr) + `', 0, ` + i64(p2) + `, '2026-04-02'),
			(` + i64(sid(apr, 42)) + `, 12, '', '', '` + ts(apr) + `', 0, ` + i64(pFirst) + `, '2026-04-02'),
			(` + i64(sid(apr, 43)) + `, 12, '', '', '` + ts(apr) + `', 0, ` + i64(p1) + `, '2026-04-03'),
			(` + i64(sid(apr, 44)) + `, 11, '', '', '` + ts(apr) + `', 0, ` + i64(p1) + `, NULL),
			(` + i64(sid(apr, 45)) + `, 11, '', '', '` + ts(apr) + `', 0, ` + i64(p2) + `, NULL),
			(` + i64(sid(apr, 46)) + `, 13, '', '', '` + ts(apr) + `', 0, ` + i64(p1) + `, NULL),
			(` + i64(sid(apr, 47)) + `, 13, '', '', '` + ts(apr) + `', 0, ` + i64(p2) + `, NULL)`,
		`INSERT INTO statuses (id, account_id, text, created_at, visibility, local_only) VALUES (` + i64(localOnly) + `, 1, 'only for the instance', '` + ts(jun) + `', 0, true)`,
		`INSERT INTO mentions (account_id, status_id) VALUES (1, ` + i64(sid(apr, 31)) + `), (1, ` + i64(sid(apr, 32)) + `), (1, ` + i64(sid(apr, 33)) + `), (1, ` + i64(sid(apr, 34)) + `)`,
		`INSERT INTO status_stats (status_id, favourites_count, reblogs_count) VALUES
			(` + i64(p1) + `, 10, 1), (` + i64(p2) + `, 2, 5), (` + i64(p3) + `, 100, 50), (` + i64(p4) + `, 0, 0),
			(` + i64(p5) + `, 500, 500), (` + i64(localOnly) + `, 50, 50), (` + i64(pEarly) + `, 900, 900), (` + i64(pOld) + `, 1000, 1000)`,
		`INSERT INTO favourites (account_id, status_id) SELECT a, s FROM (VALUES
			(2, ` + i64(p1) + `), (2, ` + i64(p2) + `), (2, ` + i64(p3) + `), (5, ` + i64(p1) + `), (8, ` + i64(p1) + `),
			(3, ` + i64(p1) + `), (3, ` + i64(p2) + `), (3, ` + i64(p3) + `), (3, ` + i64(p4) + `),
			(4, ` + i64(p1) + `), (4, ` + i64(p2) + `), (4, ` + i64(p3) + `), (4, ` + i64(pFirst) + `),
			(6, ` + i64(p1) + `), (6, ` + i64(p2) + `), (6, ` + i64(p3) + `), (6, ` + i64(pFirst) + `),
			(7, ` + i64(p1) + `), (7, ` + i64(p2) + `), (7, ` + i64(p3) + `), (7, ` + i64(pFirst) + `),
			(9, ` + i64(p1) + `), (9, ` + i64(p2) + `), (9, ` + i64(p3) + `), (9, ` + i64(pFirst) + `),
			(10, ` + i64(p1) + `), (10, ` + i64(p2) + `), (10, ` + i64(p3) + `), (10, ` + i64(pFirst) + `),
			(11, ` + i64(p1) + `), (11, ` + i64(p2) + `), (11, ` + i64(p3) + `), (11, ` + i64(pFirst) + `),
			(13, ` + i64(p1) + `), (13, ` + i64(p2) + `), (13, ` + i64(p3) + `), (13, ` + i64(pFirst) + `),
			(2, ` + i64(pOld) + `), (2, ` + i64(pEarly) + `), (2, ` + i64(p4) + `)) v(a, s)`,
		`INSERT INTO mutes (account_id, target_account_id) VALUES (1, 4)`,
		`INSERT INTO blocks (account_id, target_account_id) VALUES (1, 6), (11, 1)`,
		`INSERT INTO follows (account_id, target_account_id, created_at) VALUES
			(2, 1, '2026-03-01'), (5, 1, '2025-05-01'), (8, 1, '2026-01-01 02:00'), (1, 2, '2026-06-01'), (1, 5, '2025-06-01')`,
		`INSERT INTO tags (id, name, display_name) VALUES (1, 'bolha', 'Bolha'), (2, 'other', NULL), (3, 'secret', NULL)`,
		`INSERT INTO statuses_tags (status_id, tag_id) VALUES (` + i64(p1) + `, 1), (` + i64(p2) + `, 1), (` + i64(p1) + `, 2),
			(` + i64(p3) + `, 3), (` + i64(p4) + `, 3), (` + i64(p3) + `, 3), (` + i64(localOnly) + `, 3), (` + i64(localOnly) + `, 3)`,
	}
	for _, q := range fixtures {
		if _, err := admin.Exec(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}

	a, err := src.account(ctx, "GUTO")
	if err != nil || a.ID != 1 || a.Username != "guto" {
		t.Fatalf("account: %+v %v", a, err)
	}
	if _, err := src.account(ctx, "gone"); err != errNoAccount {
		t.Errorf("suspended account found: %v", err)
	}
	if _, err := src.account(ctx, "joao"); err != errNoAccount {
		t.Errorf("remote account found as local: %v", err)
	}
	r, err := src.build(ctx, a, 2026, testNow)
	if err != nil {
		t.Fatal(err)
	}
	// Posts: first, p1, p2, p3, p4, late, localOnly (not the deleted one, the boost or last year's).
	if r.Posts != 7 || r.FavsReceived != 162 || r.BoostsReceived != 106 {
		t.Errorf("totals: %d posts, %d favs, %d boosts", r.Posts, r.FavsReceived, r.BoostsReceived)
	}
	if r.AutoDelete != 14 {
		t.Errorf("auto delete: %d days, want 14", r.AutoDelete)
	}
	if r.NewFollowers != 1 || r.NewFollowing != 1 {
		t.Errorf("follows: %d followers, %d following", r.NewFollowers, r.NewFollowing)
	}
	if r.TopFav == nil || !r.TopFav.Open || r.TopFav.ID != p1 || r.TopFav.Text != "the most liked post" || r.TopFav.Favs != 10 ||
		r.TopFav.URL != "https://bolha.example/@guto/"+i64(p1) {
		t.Errorf("top fav (followers-only, local-only, deleted and last year's posts must not win): %+v", r.TopFav)
	}
	if r.TopBoost == nil || r.TopBoost.ID != p2 || r.TopBoost.Text != "" || r.TopBoost.Warning != "cw here" {
		t.Errorf("top boost (a warned post shows the warning only): %+v", r.TopBoost)
	}
	if r.FirstPost == nil || r.FirstPost.ID != pFirst {
		t.Errorf("first post (the year is São Paulo's): %+v", r.FirstPost)
	}
	if p := r.TopLocal; p == nil || p.Acct != "maria" || p.Favs != 3 || p.Mentions != 0 || p.URL != "https://bolha.example/@maria" {
		t.Errorf("top local (bot, muted, suspended, silenced, who blocked them and ANO_IGNORE out; a direct or limited message and a fav on a DM don't count): %+v", p)
	}
	if p := r.TopRemote; p == nil || p.Acct != "joao@else.example" || p.Favs != 1 || p.Boosts != 1 || p.Mentions != 1 {
		t.Errorf("top remote (blocked account, blocked domain and undone boosts out): %+v", p)
	}
	if r.Hashtag == nil || r.Hashtag.Name != "Bolha" || r.Hashtag.Count != 2 {
		t.Errorf("hashtag (only public or unlisted posts): %+v", r.Hashtag)
	}
	if r.BusiestMonth == nil || r.BusiestMonth.Name != "3" || r.BusiestMonth.Count != 2 {
		t.Errorf("month: %+v", r.BusiestMonth)
	}
	if r.BusiestDay == nil || r.BusiestDay.Name != "2026-04-01" || r.BusiestDay.Count != 2 {
		t.Errorf("day (São Paulo's: 23:30 on Apr 1 is not Apr 2): %+v", r.BusiestDay)
	}
	if len(r.Hashtags) != 2 || r.Hashtags[0] != (count{"Bolha", 2}) || r.Hashtags[1] != (count{"other", 1}) || r.Hashtag == nil || *r.Hashtag != r.Hashtags[0] {
		t.Errorf("hashtags (only public or unlisted posts): %+v", r.Hashtags)
	}
	if len(r.Talkers) != 1 || r.Talkers[0].Acct != "joao@else.example" || r.Talkers[0].Mentions != 1 {
		t.Errorf("talkers (the same people left out; direct and limited messages don't count): %+v", r.Talkers)
	}

	// A link that isn't https is dropped.
	if _, err := admin.Exec(ctx, `DELETE FROM favourites WHERE account_id = 5; DELETE FROM statuses WHERE account_id = 5`); err != nil {
		t.Fatal(err)
	}
	r, err = src.build(ctx, a, 2026, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if p := r.TopRemote; p == nil || p.Acct != "ana@far.example" || p.URL != "" {
		t.Errorf("remote with a javascript: url: %+v", p)
	}

	// Without the policy, no auto delete (maria's is turned off).
	if days := src.autoDelete(ctx, account{ID: 2, Username: "maria"}); days != 0 {
		t.Errorf("disabled policy: %d days", days)
	}

	// An empty year is a report with zeros, not an error.
	r, err = src.build(ctx, a, 2023, testNow)
	if err != nil || r.Posts != 0 || r.TopFav != nil || r.TopLocal != nil || r.Hashtag != nil {
		t.Errorf("empty year: %+v %v", r, err)
	}

	// The app's user cannot read the secret columns nor write.
	if _, err := src.pool.Exec(ctx, `SELECT private_key FROM accounts LIMIT 1`); err == nil {
		t.Error("ano can read accounts.private_key")
	}
	if _, err := src.pool.Exec(ctx, `SELECT email FROM users LIMIT 1`); err == nil {
		t.Error("ano can read users")
	}
	if _, err := src.pool.Exec(ctx, `UPDATE statuses SET text = 'x'`); err == nil {
		t.Error("ano can write")
	}
}

func i64(v int64) string { return strconv.FormatInt(v, 10) }

func ts(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") }
