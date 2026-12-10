package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The report is read from the instance's database with a read-only user (docs/database.sql,
// decision 0003). Every query starts from the person's own account and uses an index the
// instance already has; the slowest one took 2.4 s on bolha.us for its busiest accounts, cold
// (decision 0002). One report at a time, one query at a time: the database is shared with
// the instance.

// zone: a year is the year in São Paulo, the instance's home.
var zone = mustZone("America/Sao_Paulo")

func mustZone(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone("-03", -3*3600) // no tzdata: Brazil has had no DST since 2019
	}
	return l
}

// report is what ano keeps and shows. It is stored as JSON (store.go): renaming a field
// makes old reports lose it, so add, don't rename.
type report struct {
	Year      int       `json:"year"`
	Generated time.Time `json:"generated"`
	// Open: made by queries that leave local-only posts out of the featured posts and the
	// hashtags. Older reports lack it, and the public page shows neither for them.
	Open bool `json:"open,omitempty"`

	Posts          int64 `json:"posts"`         // posts written in the year (boosts and deleted posts not counted)
	FavsReceived   int64 `json:"favs_received"` // on those posts
	BoostsReceived int64 `json:"boosts_received"`
	NewFollowers   int64 `json:"new_followers"` // started following in the year and still follow
	NewFollowing   int64 `json:"new_following"` // followed in the year and still followed

	// AutoDelete: the account deletes its old posts automatically (Mastodon's "automated post
	// deletion"), after this many days; 0 when it doesn't. Explains a low post count.
	AutoDelete int64 `json:"auto_delete,omitempty"`

	TopFav    *post `json:"top_fav,omitempty"`   // most liked public or unlisted post
	TopBoost  *post `json:"top_boost,omitempty"` // most boosted one
	FirstPost *post `json:"first_post,omitempty"`

	TopLocal  *person  `json:"top_local,omitempty"`  // who interacted most, from the instance
	TopRemote *person  `json:"top_remote,omitempty"` // and from outside it
	Talkers   []person `json:"talkers,omitempty"`    // who mentioned the person most, top 10

	Hashtag      *count  `json:"hashtag,omitempty"`       // most used, on public or unlisted posts
	Hashtags     []count `json:"hashtags,omitempty"`      // the top 10 of them, Hashtag first
	BusiestMonth *count  `json:"busiest_month,omitempty"` // Name is the month number, 1–12
	BusiestDay   *count  `json:"busiest_day,omitempty"`   // Name is the date in São Paulo, 2006-01-02
}

type post struct {
	ID      int64     `json:"id,string"`
	URL     string    `json:"url"`
	Text    string    `json:"text"`    // the start of the post; empty when it has a content warning
	Warning string    `json:"warning"` // the content warning, shown instead of the text
	Favs    int64     `json:"favs"`
	Boosts  int64     `json:"boosts"`
	Date    time.Time `json:"date"`
	// Open: chosen by a report that leaves local-only posts out, so it may go on the public
	// page. Reports made before that don't have it, and their posts stay off that page.
	Open bool `json:"open,omitempty"`
}

type person struct {
	Acct     string `json:"acct"` // user, or user@domain outside the instance
	Name     string `json:"name"`
	URL      string `json:"url"`
	Favs     int64  `json:"favs"`
	Boosts   int64  `json:"boosts"`
	Mentions int64  `json:"mentions"` // replies included: a reply mentions the person
}

type count struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// Weights of an interaction when choosing who interacted most (shown on the page).
const (
	weightFav     = 1
	weightBoost   = 2
	weightMention = 3
)

// talkersShown: how many of those who mentioned the person most the page lists.
const talkersShown = 10

// textChars: how much of a post the page shows.
const textChars = 280

var errNoAccount = errors.New("no such local account")

// errBusy: another report is being made and didn't finish in time to start this one.
var errBusy = errors.New("busy")

// queueWait: how long a report waits for the one before it.
const queueWait = 8 * time.Second

// account is what ano needs to know about the person who signed in.
type account struct {
	ID       int64
	Username string
	Created  time.Time
}

// source reads reports. *pgSource in production; the server tests use a fake.
type source interface {
	account(ctx context.Context, username string) (account, error)
	build(ctx context.Context, a account, year int, now time.Time) (report, error)
}

type pgSource struct {
	pool  *pgxpool.Pool
	inst  string        // instance URL, for the links to posts and local profiles
	sem   chan struct{} // reports being built at once
	limit time.Duration // per query
	skip  []string      // local usernames left out of "interacted most" (ANO_IGNORE)
}

func openSource(ctx context.Context, c dbConfig, instance string) (*pgSource, error) {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.user, c.password),
		Host:     net.JoinHostPort(c.host, c.port),
		Path:     "/" + c.name,
		RawQuery: url.Values{"sslmode": {c.sslMode}}.Encode(),
	}
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, fmt.Errorf("database settings: %w", err)
	}
	cfg.MaxConns = 2
	// pgBouncer in transaction mode keeps no prepared statements.
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	// One report at a time: the second connection stays free for the account lookups.
	skip := c.ignore
	if skip == nil {
		skip = []string{}
	}
	return &pgSource{pool: pool, inst: instance, sem: make(chan struct{}, 1), limit: 10 * time.Second, skip: skip}, nil
}

func (s *pgSource) Close() { s.pool.Close() }

func (s *pgSource) account(ctx context.Context, username string) (account, error) {
	var a account
	err := s.pool.QueryRow(ctx, `SELECT id, username, created_at FROM accounts
		WHERE domain IS NULL AND lower(username) = lower($1) AND suspended_at IS NULL`, username).Scan(&a.ID, &a.Username, &a.Created)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, errNoAccount
	}
	return a, err
}

// yearBounds: the year in São Paulo as status ids (Mastodon's ids start with the
// creation time in milliseconds, shifted 16 bits) and as UTC timestamps (the
// timestamp columns hold UTC without a zone).
func yearBounds(year int) (loID, hiID int64, lo, hi string) {
	from := time.Date(year, 1, 1, 0, 0, 0, 0, zone)
	to := time.Date(year+1, 1, 1, 0, 0, 0, 0, zone)
	const f = "2006-01-02 15:04:05"
	return from.UnixMilli() << 16, to.UnixMilli() << 16, from.UTC().Format(f), to.UTC().Format(f)
}

// The person's own posts of the year: not boosts, not deleted.
const ownPosts = `s.account_id = $1 AND s.id >= $2 AND s.id < $3 AND s.reblog_of_id IS NULL AND s.deleted_at IS NULL`

// A post that may stand for the year: public or unlisted (never followers-only or direct),
// and not local-only (the bolha.us build has local_only; read through to_jsonb so ano
// still runs on an instance without that column).
const showable = ` AND s.visibility IN (0, 1) AND NOT COALESCE((to_jsonb(s)->>'local_only')::boolean, false)`

// Who may appear as "interacted most": not the person, not someone they blocked or muted
// or whose domain they blocked, not someone who blocked them, not a suspended or silenced
// account, not a bot, not a local account the instance listed in ANO_IGNORE ($4).
const personOK = `a.id <> $1 AND a.suspended_at IS NULL AND a.silenced_at IS NULL
	AND COALESCE(a.actor_type, 'Person') NOT IN ('Service', 'Application')
	AND NOT (a.domain IS NULL AND lower(a.username) = ANY($4::text[]))
	AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.account_id = $1 AND b.target_account_id = a.id)
	AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.account_id = a.id AND b.target_account_id = $1)
	AND NOT EXISTS (SELECT 1 FROM mutes m WHERE m.account_id = $1 AND m.target_account_id = a.id)
	AND NOT EXISTS (SELECT 1 FROM account_domain_blocks d WHERE d.account_id = $1 AND d.domain = a.domain)`

func (s *pgSource) build(ctx context.Context, a account, year int, now time.Time) (report, error) {
	wait := time.NewTimer(queueWait)
	defer wait.Stop()
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-wait.C:
		return report{}, errBusy
	case <-ctx.Done():
		return report{}, ctx.Err()
	}
	r := report{Year: year, Generated: now, Open: true}
	r.AutoDelete = s.autoDelete(ctx, a)
	loID, hiID, lo, hi := yearBounds(year)
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return r, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read-only
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", s.limit.Milliseconds())); err != nil {
		return r, err
	}
	steps := []struct {
		name string
		run  func() error
	}{
		{"totals", func() error {
			return tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(ss.favourites_count), 0), COALESCE(sum(ss.reblogs_count), 0)
				FROM statuses s LEFT JOIN status_stats ss ON ss.status_id = s.id WHERE `+ownPosts,
				a.ID, loID, hiID).Scan(&r.Posts, &r.FavsReceived, &r.BoostsReceived)
		}},
		{"follows", func() error {
			return tx.QueryRow(ctx, `SELECT
				(SELECT count(*) FROM follows WHERE target_account_id = $1 AND created_at >= $2::timestamp AND created_at < $3::timestamp),
				(SELECT count(*) FROM follows WHERE account_id = $1 AND created_at >= $2::timestamp AND created_at < $3::timestamp)`,
				a.ID, lo, hi).Scan(&r.NewFollowers, &r.NewFollowing)
		}},
		{"top fav", func() (err error) { r.TopFav, err = s.topPost(ctx, tx, a, loID, hiID, "favourites_count"); return }},
		{"top boost", func() (err error) { r.TopBoost, err = s.topPost(ctx, tx, a, loID, hiID, "reblogs_count"); return }},
		{"first post", func() (err error) { r.FirstPost, err = s.firstPost(ctx, tx, a, loID, hiID); return }},
		{"people", func() (err error) {
			r.TopLocal, r.TopRemote, r.Talkers, err = s.topPeople(ctx, tx, a, loID, hiID)
			return
		}},
		{"hashtags", func() (err error) {
			r.Hashtags, err = counts(tx.Query(ctx, `SELECT COALESCE(NULLIF(t.display_name, ''), t.name), count(*)
				FROM statuses s JOIN statuses_tags st ON st.status_id = s.id JOIN tags t ON t.id = st.tag_id
				WHERE `+ownPosts+showable+` GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 10`, a.ID, loID, hiID))
			if len(r.Hashtags) > 0 {
				r.Hashtag = &r.Hashtags[0]
			}
			return
		}},
		{"month", func() (err error) {
			r.BusiestMonth, err = oneCount(tx.QueryRow(ctx, `SELECT extract(month FROM (s.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'America/Sao_Paulo')::int::text, count(*)
				FROM statuses s WHERE `+ownPosts+` GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 1`, a.ID, loID, hiID))
			return
		}},
		{"day", func() (err error) {
			// the earliest of the busiest days, so the answer never changes between runs
			r.BusiestDay, err = oneCount(tx.QueryRow(ctx, `SELECT to_char((s.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'America/Sao_Paulo', 'YYYY-MM-DD'), count(*)
				FROM statuses s WHERE `+ownPosts+` GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 1`, a.ID, loID, hiID))
			return
		}},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			return r, fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return r, nil
}

func counts(rows pgx.Rows, err error) ([]count, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []count
	for rows.Next() {
		var c count
		if err := rows.Scan(&c.Name, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func oneCount(row pgx.Row) (*count, error) {
	var c count
	if err := row.Scan(&c.Name, &c.Count); errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &c, nil
}

// topPost: the post with the most of one counter (favourites_count or reblogs_count).
// None when nothing got any.
func (s *pgSource) topPost(ctx context.Context, tx pgx.Tx, a account, loID, hiID int64, by string) (*post, error) {
	if by != "favourites_count" && by != "reblogs_count" {
		return nil, fmt.Errorf("topPost: %q", by) // column names are never from input
	}
	return s.scanPost(a, tx.QueryRow(ctx, `SELECT s.id, s.text, COALESCE(s.spoiler_text, ''), s.created_at, ss.favourites_count, ss.reblogs_count
		FROM statuses s JOIN status_stats ss ON ss.status_id = s.id
		WHERE `+ownPosts+showable+` AND ss.`+by+` > 0
		ORDER BY ss.`+by+` DESC, s.id LIMIT 1`, a.ID, loID, hiID))
}

func (s *pgSource) firstPost(ctx context.Context, tx pgx.Tx, a account, loID, hiID int64) (*post, error) {
	return s.scanPost(a, tx.QueryRow(ctx, `SELECT s.id, s.text, COALESCE(s.spoiler_text, ''), s.created_at,
			COALESCE(ss.favourites_count, 0), COALESCE(ss.reblogs_count, 0)
		FROM statuses s LEFT JOIN status_stats ss ON ss.status_id = s.id
		WHERE `+ownPosts+showable+` ORDER BY s.id LIMIT 1`, a.ID, loID, hiID))
}

func (s *pgSource) scanPost(a account, row pgx.Row) (*post, error) {
	var p post
	var text string
	if err := row.Scan(&p.ID, &text, &p.Warning, &p.Date, &p.Favs, &p.Boosts); errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	p.Date, p.Open = p.Date.UTC(), true
	p.URL = fmt.Sprintf("%s/@%s/%d", s.inst, a.Username, p.ID)
	if p.Warning == "" {
		p.Text = excerpt(text, textChars)
	}
	return &p, nil
}

// autoDelete: after how many days the account deletes its old posts, 0 if it doesn't. Outside
// the report's transaction and never fatal: without the grant (docs/database.sql) the report
// is made without it.
func (s *pgSource) autoDelete(ctx context.Context, a account) int64 {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var days int64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(max((min_status_age + 86399) / 86400), 0)
		FROM account_statuses_cleanup_policies WHERE account_id = $1 AND enabled`, a.ID).Scan(&days)
	if err != nil {
		log.Printf("auto delete of %s: %v", a.Username, err)
		return 0
	}
	return days
}

// topPeople: who interacted most with the person's posts of the year, one from the
// instance and one from outside. Favourites and boosts of their posts (direct and limited
// posts left out, undone boosts too), and the posts that mention them (replies mention them too).
//
// talkers: from the same pass, the 10 who mentioned them most, local or not, with the same
// people left out.
func (s *pgSource) topPeople(ctx context.Context, tx pgx.Tx, a account, loID, hiID int64) (local, remote *person, talkers []person, err error) {
	rows, err := tx.Query(ctx, `WITH mine AS (
			SELECT s.id FROM statuses s WHERE `+ownPosts+` AND s.visibility NOT IN (3, 4)
		), i AS (
			SELECT f.account_id, 1 AS fav, 0 AS boost, 0 AS mention FROM favourites f JOIN mine ON mine.id = f.status_id
			UNION ALL
			SELECT s.account_id, 0, 1, 0 FROM statuses s JOIN mine ON mine.id = s.reblog_of_id WHERE s.deleted_at IS NULL
			UNION ALL
			SELECT s.account_id, 0, 0, 1 FROM mentions mn JOIN statuses s ON s.id = mn.status_id
				WHERE mn.account_id = $1 AND mn.status_id >= $2 AND mn.status_id < $3 AND mn.silent IS NOT TRUE
				AND s.visibility NOT IN (3, 4) AND s.deleted_at IS NULL
		), totals AS (
			SELECT i.account_id, sum(fav) AS favs, sum(boost) AS boosts, sum(mention) AS mentions,
				sum(fav)*`+fmt.Sprint(weightFav)+` + sum(boost)*`+fmt.Sprint(weightBoost)+` + sum(mention)*`+fmt.Sprint(weightMention)+` AS points
			FROM i GROUP BY i.account_id
		), ranked AS (
			SELECT a.username, a.domain, COALESCE(a.display_name, ''), COALESCE(a.url, a.uri, ''),
				t.favs, t.boosts, t.mentions,
				row_number() OVER (PARTITION BY a.domain IS NULL ORDER BY t.points DESC, t.account_id) AS n,
				CASE WHEN t.mentions > 0 THEN row_number() OVER (ORDER BY t.mentions DESC, t.account_id) END AS m
			FROM totals t JOIN accounts a ON a.id = t.account_id
			WHERE `+personOK+`
		)
		SELECT * FROM ranked WHERE n = 1 OR m <= `+fmt.Sprint(talkersShown)+` ORDER BY m NULLS LAST`, a.ID, loID, hiID, s.skip)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p person
		var username string
		var domain *string
		var n int64
		var m *int64
		if err := rows.Scan(&username, &domain, &p.Name, &p.URL, &p.Favs, &p.Boosts, &p.Mentions, &n, &m); err != nil {
			return nil, nil, nil, err
		}
		if domain == nil {
			p.Acct, p.URL = username, s.inst+"/@"+username
		} else {
			p.Acct = username + "@" + *domain
			if !strings.HasPrefix(p.URL, "https://") {
				p.URL = ""
			}
		}
		if p.Name == "" {
			p.Name = username
		}
		if n == 1 {
			q := p
			if domain == nil {
				local = &q
			} else {
				remote = &q
			}
		}
		if m != nil && *m <= talkersShown {
			talkers = append(talkers, p)
		}
	}
	return local, remote, talkers, rows.Err()
}

// excerpt: the first n characters of a post, on a word boundary, whitespace folded.
func excerpt(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	cut := []rune(text)[:n]
	if i := strings.LastIndexByte(string(cut), ' '); i > n/2 {
		return string(cut)[:i] + "…"
	}
	return string(cut) + "…"
}
