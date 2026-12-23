// ano is a year in review for the people of a Mastodon instance: their most liked and
// most boosted posts, who started following them, whom they followed, and who interacted
// with them most, inside and outside the instance. The person signs in with the instance,
// asks for the report, and ano reads it from the instance's database (read-only) and
// keeps it until they ask again on another day. See README.md.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // the year is São Paulo's, whatever the image carries
	"unicode"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/logkit"
	"gitlab.gutocarvalho.net/open/base/goweb/metrics"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed assets
var assetFS embed.FS

// config holds every setting. All of them come from ANO_* environment variables
// (see .env.example); nothing is read from disk.
type config struct {
	listen  string // address to listen on, host:port; ":8080" listens on every address
	lang    string // language when the browser asks for neither pt nor en
	family  string // bolha (yellow) or gcn (red): the look, see VISUAL.md
	dataDir string // the SQLite file with the reports people asked for (ANO_DATA)

	instance     string // the Mastodon instance, https://...: sign-in and the links to posts
	baseURL      string // ano's own public URL (the OAuth callback hangs off it)
	hashtag      string // added to the share post, without # (ANO_HASHTAG), may be empty
	secret       string // signs the session cookies
	clientID     string // the OAuth app on the instance (scope profile)
	clientSecret string
	// the second app on the instance, for posting the card (scopes profile write:media
	// write:statuses, decision 0006); optional: without it there is no "post the card"
	postClientID     string
	postClientSecret string

	storeURL string // ano's own PostgreSQL, from ANO_STORE_*; empty: SQLite in dataDir

	db dbConfig // the instance's PostgreSQL, read with a read-only user (docs/database.sql)

	metrics metrics.Config // the /metrics listener; off when empty
}

type dbConfig struct {
	host, port, name, user, password, sslMode string
	// local accounts never shown as "interacted most" (ANO_IGNORE): service accounts not
	// marked as bots, such as a monitor or the instance's announcement accounts
	ignore []string
}

// usernames: ANO_IGNORE's comma- or space-separated list, lowercased, @ dropped.
func usernames(v string) []string {
	out := []string{}
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		out = append(out, strings.ToLower(strings.TrimPrefix(f, "@")))
	}
	return out
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func loadConfig() (config, error) {
	c := config{
		listen:           env("ANO_LISTEN", ":8080"),
		lang:             env("ANO_LANG", "en"),
		family:           env("ANO_FAMILY", "bolha"),
		dataDir:          env("ANO_DATA", "/data"),
		instance:         strings.TrimRight(os.Getenv("ANO_INSTANCE"), "/"),
		baseURL:          strings.TrimRight(os.Getenv("ANO_BASE_URL"), "/"),
		hashtag:          strings.TrimPrefix(os.Getenv("ANO_HASHTAG"), "#"),
		secret:           os.Getenv("ANO_SECRET"),
		clientID:         os.Getenv("ANO_CLIENT_ID"),
		clientSecret:     os.Getenv("ANO_CLIENT_SECRET"),
		postClientID:     os.Getenv("ANO_POST_CLIENT_ID"),
		postClientSecret: os.Getenv("ANO_POST_CLIENT_SECRET"),
		db: dbConfig{
			host:     env("ANO_DB_HOST", "127.0.0.1"),
			port:     env("ANO_DB_PORT", "5432"),
			name:     env("ANO_DB_NAME", "mastodon_production"),
			user:     env("ANO_DB_USER", "ano"),
			password: os.Getenv("ANO_DB_PASSWORD"),
			sslMode:  env("ANO_DB_SSLMODE", "disable"),
			ignore:   usernames(os.Getenv("ANO_IGNORE")),
		},
	}
	if c.family != "bolha" && c.family != "gcn" {
		return c, fmt.Errorf("ANO_FAMILY must be bolha or gcn, got %q", c.family)
	}
	if _, _, err := net.SplitHostPort(c.listen); err != nil {
		return c, fmt.Errorf("ANO_LISTEN must be host:port or :port, got %q", c.listen)
	}
	c.metrics.Listen = os.Getenv("ANO_METRICS_LISTEN")
	if c.metrics.Check() != nil {
		return c, fmt.Errorf("ANO_METRICS_LISTEN must be host:port or :port, got %q", c.metrics.Listen)
	}
	if _, ok := translations[c.lang]; !ok {
		return c, fmt.Errorf("ANO_LANG must be pt or en, got %q", c.lang)
	}
	if !strings.HasPrefix(c.instance, "https://") {
		return c, fmt.Errorf("ANO_INSTANCE must be the instance's https URL, e.g. https://bolha.us, got %q", c.instance)
	}
	if strings.IndexFunc(c.hashtag, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) >= 0 {
		return c, fmt.Errorf("ANO_HASHTAG must be letters, digits or _, e.g. MeuAnoNaBolha, got %q", c.hashtag)
	}
	if !strings.HasPrefix(c.baseURL, "https://") {
		return c, fmt.Errorf("ANO_BASE_URL must be ano's public https URL, e.g. https://ano.bolha.us, got %q", c.baseURL)
	}
	if len(c.secret) < 32 {
		return c, errors.New("ANO_SECRET must have at least 32 characters (changing it signs everyone out)")
	}
	if c.clientID == "" || c.clientSecret == "" {
		return c, errors.New("ANO_CLIENT_ID and ANO_CLIENT_SECRET are required: an app on the instance with the scope profile")
	}
	if (c.postClientID == "") != (c.postClientSecret == "") {
		return c, errors.New("ANO_POST_CLIENT_ID and ANO_POST_CLIENT_SECRET go together: an app on the instance with the scopes profile write:media write:statuses, or neither")
	}
	if c.db.password == "" {
		return c, errors.New("ANO_DB_PASSWORD is required (the read-only user of docs/database.sql)")
	}
	var err error
	c.storeURL, err = storeURL()
	return c, err
}

// authConfig: sign in with the instance. Everyone with an account there may sign in
// (SignInWithoutRole); what they see is decided per person, by their account.
func (c config) authConfig() auth.Config {
	return auth.Config{
		App:     "ano",
		BaseURL: c.baseURL,
		Secret:  []byte(c.secret),
		Providers: []auth.Provider{&auth.Mastodon{
			ProviderInfo: auth.ProviderInfo{ID: "mastodon", Label: strings.TrimPrefix(c.instance, "https://"), SignInWithoutRole: true},
			Instance:     c.instance, ClientID: c.clientID, ClientSecret: c.clientSecret,
		}},
	}
}

// healthURL is where the container healthcheck finds the server. It follows
// ANO_LISTEN: a wildcard or empty host means "this machine".
func healthURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

func healthcheck() int {
	u, err := healthURL(env("ANO_LISTEN", ":8080"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(u) // #nosec G107 -- local health probe, URL built from our own listen address
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func main() {
	health := flag.Bool("healthcheck", false, "probe the local server and exit (for the container healthcheck)")
	flag.Parse()
	if *health {
		os.Exit(healthcheck())
	}
	logkit.Init("ano", version) // one JSON object per line from here on
	cfg, err := loadConfig()
	if err != nil {
		logkit.Fatal(err)
	}
	tmpl, err := parseTemplates()
	if err != nil {
		logkit.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	src, err := openSource(ctx, cfg.db, cfg.instance)
	if err != nil {
		logkit.Fatal(err)
	}
	defer src.Close()
	file := filepath.Join(cfg.dataDir, "ano.db")
	var st *store
	if cfg.storeURL != "" {
		st, err = openPostgres(cfg.storeURL, file)
	} else if st, err = openStore(file); err != nil {
		err = fmt.Errorf("reports file in ANO_DATA=%s: %w", cfg.dataDir, err)
	}
	if err != nil {
		logkit.Fatal(err)
	}
	defer st.Close()
	s, err := newServer(cfg, tmpl, src, st)
	if err != nil {
		logkit.Fatal(err)
	}
	if err := s.withAuth(cfg.authConfig()); err != nil {
		logkit.Fatal(err)
	}
	go s.dropExpired(ctx)
	m := s.newMetrics()
	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           m.HTTP(s.routes()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second, // keep every handler's own budget below this
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if err := m.Start(ctx, cfg.metrics.Listen); err != nil {
		logkit.Fatal(err)
	}
	log.Printf("ano %s listening on %s", version, cfg.listen)
	if err := s.probes.Serve(ctx, srv); err != nil { // returns after the requests in flight end
		logkit.Fatal(err)
	}
}
