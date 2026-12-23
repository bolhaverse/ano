package main

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/auth"
	"gitlab.gutocarvalho.net/open/base/goweb/auth/authdb"
	"gitlab.gutocarvalho.net/open/base/goweb/probe"
	"gitlab.gutocarvalho.net/open/bolha/ano/internal/relnotes"
)

type server struct {
	cfg  config
	tmpl *template.Template
	src  source
	st   *store

	mu       sync.Mutex
	accounts map[string]cachedAccount // looked-up accounts, by lowercase username
	http     *http.Client             // calls to the instance when posting the card
	auth     *auth.Auth               // nil only in tests, which set user and csrf themselves
	now      func() time.Time

	// user: the local username of whoever signed in. csrf: the hidden input of the forms,
	// and protect: the check of the POSTs. All three come from auth (withAuth).
	user    func(r *http.Request) (string, bool)
	csrf    func(w http.ResponseWriter, r *http.Request) template.HTML
	protect func(http.Handler) http.Handler

	probes *probe.Probes // /livez, /readyz and the stop
	authDB *auth.DB      // the sessions that ended, with PostgreSQL; else nil
}

func newServer(cfg config, tmpl *template.Template, src source, st *store) (*server, error) {
	s := &server{probes: probe.New(), cfg: cfg, tmpl: tmpl, src: src, st: st, now: time.Now, accounts: map[string]cachedAccount{},
		http:    &http.Client{Timeout: 15 * time.Second},
		user:    func(*http.Request) (string, bool) { return "", false },
		csrf:    func(http.ResponseWriter, *http.Request) template.HTML { return "" },
		protect: func(h http.Handler) http.Handler { return h },
	}
	// Not the instance's: the reports already made still open. And only SQLite: PostgreSQL is shared,
	// so if it stops every replica would leave at once, and nobody would see ano's own error page.
	if cfg.storeURL == "" {
		s.probes.Check("database", st.db.PingContext)
	}
	return s, nil
}

// withAuth turns on sign-in with the instance.
func (s *server) withAuth(ac auth.Config) error {
	ac.Title, ac.Family, ac.Version = "ano", s.cfg.family, version
	ac.Lang = s.language
	ac.OnError = func(w http.ResponseWriter, r *http.Request, status int, _ string) { s.renderError(w, r, status) }
	ac.OnEvent = func(_ *http.Request, e auth.Event) {
		log.Printf("auth %s %s:%s %s", e.Kind, e.Source, e.Account, e.Detail) // never tokens
	}
	if s.cfg.storeURL != "" { // signing out at one replica ends the session at the others
		d, err := authdb.Setup(s.cfg.storeURL, &ac, nil)
		if err != nil {
			return err
		}
		s.authDB = d
	}
	a, err := auth.New(ac)
	if err != nil {
		return err
	}
	s.auth = a
	s.user = func(r *http.Request) (string, bool) {
		u, ok := a.User(r)
		return u.ID, ok
	}
	s.csrf = a.CSRFInput
	s.protect = a.CSRF
	return nil
}

func parseTemplates() (*template.Template, error) {
	return template.New("").Funcs(funcs).ParseFS(templateFS, "templates/*.html")
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	s.probes.Register(mux)                      // /livez and /readyz
	mux.Handle("GET /healthz", s.probes.Live()) // the old name, for the container healthcheck
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, "User-agent: *\nDisallow: /\n")
	})
	assets, err := fs.Sub(assetFS, "assets")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServerFS(assets)))
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("POST /generate", s.protect(http.HandlerFunc(s.handleGenerate)))
	mux.Handle("POST /forget", s.protect(http.HandlerFunc(s.handleForget)))
	mux.Handle("POST /public", s.protect(http.HandlerFunc(s.handlePublic)))
	mux.Handle("POST /card/post", s.protect(http.HandlerFunc(s.handleCardPost)))
	mux.HandleFunc("GET /card/callback", s.handleCardCallback)
	if s.auth != nil {
		s.auth.Register(mux)
	}
	mux.HandleFunc("GET /release-notes", s.handleNotes)
	mux.Handle("GET /release-notes.json", relnotes.JSONHandler("ano", version, releases))
	// /@username is handled here, not as a pattern: "GET /{name}" would clash with the
	// method-less sign-in routes and make the mux panic at start.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if name, ok := strings.CutPrefix(r.URL.Path, "/@"); ok && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			s.handlePublicPage(w, r, name)
			return
		}
		s.renderError(w, r, http.StatusNotFound)
	})
	return recoverPanics(securityHeaders(mux))
}

// securityHeaders go on every response. The CSP allows only the app's own files: no
// inline script or style, no third party. Loosen it per directive, with a comment
// saying why, when a page really needs more.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		// connect-src 'self': the bolha bar the edge injects (/__bolha/bar.js) fetches its menu
		// from this host. The pages themselves make no requests.
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; font-src 'self'; script-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		next.ServeHTTP(w, r)
	})
}

// recoverPanics turns a panic in one request into a 500 for that request only, and
// logs the stack. The visitor never sees the panic text.
func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				slog.Error("panic", "method", r.Method, "path", r.URL.Path, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// page is what every template gets.
type page struct {
	Lang     string
	Family   string // bolha | gcn: picks the accent and the "part of" link (VISUAL.md)
	T        map[string]string
	Version  string
	Path     string
	Notes    bool
	Releases template.HTML
	Status   int

	Instance string        // the instance's host, e.g. bolha.us
	User     string        // signed in as, empty when not
	CSRF     template.HTML // hidden input for the forms
	Year     int
	Years    []int   // the years the person can ask for
	Report   *report // nil until they ask
	CanRedo  bool    // the report can be made again today
	Left     int     // how many more times today
	ShareURL string  // compose a post with the summary on the instance
	Card     *card   // the share card's data, drawn in the browser (card.go, assets/ano-card.js)
	Owner    string  // whose report it is (the username)
	Public   bool    // the public page /@username: no people, no forms (decision 0005)
	PublicOn bool    // the owner made this year's report public
	PageURL  string  // where it is, /@username?y=year on this site
	CanPost  bool    // posting the card to the instance is set up (post.go)
	Message  string  // a one-line notice
	Wait     bool    // made today and deleted: the next one tomorrow
}

func (s *server) newPage(w http.ResponseWriter, r *http.Request) page {
	lang := s.language(w, r)
	return page{Lang: lang, Family: s.cfg.family, T: translations[lang], Version: version, Path: r.URL.Path,
		Instance: instanceHost(s.cfg.instance)}
}

func (s *server) handleNotes(w http.ResponseWriter, r *http.Request) {
	p := s.newPage(w, r)
	p.Notes, p.Releases = true, relnotes.HTML(releases)
	s.render(w, http.StatusOK, "notes.html", p)
}

// renderError shows a translated error page. Never put an internal error's text
// (database, upstream API, file paths) on a page: log it and show the status.
func (s *server) renderError(w http.ResponseWriter, r *http.Request, status int) {
	p := s.newPage(w, r)
	p.Status = status
	s.render(w, status, "error.html", p)
}

// render executes into a buffer first, so a template error becomes a clean 500
// instead of half a page.
func (s *server) render(w http.ResponseWriter, status int, name string, data page) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("template %s: %v", name, err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(buf.Bytes()) // #nosec G104 -- the client went away; nothing to do
}
