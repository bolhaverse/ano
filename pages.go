package main

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// firstYear: no report before this year, whatever the account's age.
const firstYear = 2022

// buildsPerDay: how many times a day the report of one year can be made, per account.
const buildsPerDay = 3

// buildBudget: a report must be ready well inside the server's WriteTimeout (30 s).
const buildBudget = 20 * time.Second

func instanceHost(instance string) string {
	if u, err := url.Parse(instance); err == nil && u.Host != "" {
		return u.Host
	}
	return instance
}

// years the person can ask for: from the year the account was made (or firstYear) to this one.
func (s *server) years(a account) []int {
	now := s.now().In(zone).Year()
	from := max(a.Created.In(zone).Year(), firstYear)
	var ys []int
	for y := now; y >= from; y-- {
		ys = append(ys, y)
	}
	return ys
}

// pickYear: the ?y= or form year when it is one of ys, else the latest.
func pickYear(v string, ys []int) (int, bool) {
	if v == "" {
		return ys[0], true
	}
	y, err := strconv.Atoi(v)
	if err != nil {
		return 0, false
	}
	for _, ok := range ys {
		if y == ok {
			return y, true
		}
	}
	return 0, false
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.In(zone).Date()
	by, bm, bd := b.In(zone).Date()
	return ay == by && am == bm && ad == bd
}

// accountTTL: how long a looked-up account is remembered, so opening a stored report
// doesn't touch the instance's database (decision 0002).
const accountTTL = time.Hour

type cachedAccount struct {
	a       account
	expires time.Time
}

// lookup: the local account by username, from memory when recent.
// fresh skips the remembered answer: making a report asks the database again, so an
// account suspended since it signed in stops there.
func (s *server) lookup(ctx context.Context, name string, fresh bool) (account, error) {
	key := strings.ToLower(name)
	s.mu.Lock()
	c, ok := s.accounts[key]
	s.mu.Unlock()
	if ok && !fresh && s.now().Before(c.expires) {
		return c.a, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	a, err := s.src.account(ctx, name)
	if errors.Is(err, errNoAccount) {
		s.mu.Lock()
		delete(s.accounts, key)
		s.mu.Unlock()
	}
	if err != nil {
		return a, err
	}
	s.mu.Lock()
	if len(s.accounts) > 10000 { // a ceiling; it fills again as people come back
		clear(s.accounts)
	}
	s.accounts[key] = cachedAccount{a: a, expires: s.now().Add(accountTTL)}
	s.mu.Unlock()
	return a, nil
}

// signedIn: the signed-in person's account on the instance. ok false means the page was
// already answered (not signed in, or an error).
func (s *server) signedIn(w http.ResponseWriter, r *http.Request, fresh bool) (account, bool) {
	name, ok := s.user(r)
	if !ok {
		return account{}, false
	}
	if strings.Contains(name, "@") { // only local accounts sign in with the instance
		s.renderError(w, r, http.StatusForbidden)
		return account{}, false
	}
	a, err := s.lookup(r.Context(), name, fresh)
	if errors.Is(err, errNoAccount) {
		s.renderError(w, r, http.StatusForbidden)
		return account{}, false
	}
	if err != nil {
		log.Printf("account %s: %v", name, err)
		s.renderError(w, r, http.StatusServiceUnavailable)
		return account{}, false
	}
	return a, true
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	p := s.newPage(w, r)
	if _, ok := s.user(r); !ok {
		s.render(w, http.StatusOK, "index.html", p)
		return
	}
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	p.User, p.CSRF = a.Username, s.csrf(w, r)
	if r.URL.Query().Get("forgot") == "1" {
		p.Message = p.T["forgot"]
	}
	switch v := r.URL.Query().Get("card"); v { // back from posting the card (post.go)
	case "cancelled", "failed", "expired", "other", "posted":
		p.Message = p.T["post_"+v]
	}
	p.Years = s.years(a)
	year, ok := pickYear(r.URL.Query().Get("y"), p.Years)
	if !ok {
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	p.Year, p.Owner = year, a.Username
	rep, found, err := s.st.get(a.ID, year)
	if err != nil {
		log.Printf("reading report %d/%d: %v", a.ID, year, err)
		s.renderError(w, r, http.StatusInternalServerError)
		return
	}
	used, err := s.st.buildsOn(a.ID, year, s.now())
	if err != nil {
		log.Printf("builds of %d/%d: %v", a.ID, year, err)
		used = buildsPerDay
	}
	p.Left = max(buildsPerDay-used, 0)
	p.Wait = !found && p.Left == 0
	if found {
		p.Report = &rep
		p.CanRedo = p.Left > 0
		ys, err := s.st.publicYears(a.ID)
		if err != nil {
			log.Printf("public years of %d: %v", a.ID, err)
		}
		p.PublicOn = slices.Contains(ys, year)
		p.CanPost = s.canPost()
		p.PageURL = s.cfg.baseURL + publicPath(a.Username, year)
		c := newCard(p.T, p.Lang, rep, a.Username, p.Instance, strings.TrimPrefix(s.cfg.baseURL, "https://"), s.cfg.baseURL, s.publicURL(a.ID, a.Username, year), s.cfg.hashtag)
		p.Card = &c
		// %20, not +: html/template writes + as &#43; in the attribute.
		p.ShareURL = s.cfg.instance + "/share?text=" + strings.ReplaceAll(url.QueryEscape(c.Text), "+", "%20")
	}
	s.render(w, http.StatusOK, "report.html", p)
}

// handleGenerate builds the report the person asked for, buildsPerDay times a day per
// year at most; past that the report is shown as it is.
func (s *server) handleGenerate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest)
		return
	}
	if _, ok := s.user(r); !ok {
		http.Redirect(w, r, "/login?next=/", http.StatusSeeOther)
		return
	}
	a, ok := s.signedIn(w, r, true)
	if !ok {
		return
	}
	year, ok := pickYear(r.PostForm.Get("y"), s.years(a))
	if !ok {
		s.renderError(w, r, http.StatusBadRequest)
		return
	}
	back := "/?y=" + strconv.Itoa(year)
	// One build per account and year at a time: two clicks (or two tabs) at once must not
	// both pass the once-a-day check below.
	done, ok, err := s.st.startBuild(a.ID, year, s.now())
	if err != nil {
		log.Printf("starting report %d/%d: %v", a.ID, year, err)
		s.renderError(w, r, http.StatusInternalServerError)
		return
	}
	if !ok {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	defer done()
	used, err := s.st.buildsOn(a.ID, year, s.now())
	if err != nil {
		log.Printf("builds of %d/%d: %v", a.ID, year, err)
		s.renderError(w, r, http.StatusInternalServerError)
		return
	}
	if used >= buildsPerDay {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), buildBudget)
	defer cancel()
	start := time.Now()
	rep, err := s.src.build(ctx, a, year, s.now().UTC())
	if errors.Is(err, errBusy) {
		s.renderError(w, r, http.StatusTooManyRequests)
		return
	}
	if err != nil {
		log.Printf("report %d/%d: %v", a.ID, year, err)
		s.renderError(w, r, http.StatusServiceUnavailable)
		return
	}
	log.Printf("report %d/%d built in %s", a.ID, year, time.Since(start).Round(time.Millisecond))
	if err := s.st.put(a.ID, rep); err != nil {
		log.Printf("saving report %d/%d: %v", a.ID, year, err)
		s.renderError(w, r, http.StatusInternalServerError)
		return
	}
	if err := s.st.noteBuild(a.ID, year, s.now(), used+1); err != nil {
		log.Printf("counting build %d/%d: %v", a.ID, year, err)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handleForget deletes the person's stored reports.
func (s *server) handleForget(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest)
		return
	}
	if _, ok := s.user(r); !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	a, ok := s.signedIn(w, r, false)
	if !ok {
		return
	}
	if err := s.st.forget(a.ID); err != nil {
		log.Printf("forgetting %d: %v", a.ID, err)
		s.renderError(w, r, http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/?forgot=1", http.StatusSeeOther)
}

// shareText: the post the share button opens on the instance. Only the person's own
// numbers: never who interacted with them.
// With auto-delete the posts are the ones still up; page, when public, is linked.
func shareText(t map[string]string, lang string, r report, base, page string) string {
	posts := fmt.Sprintf(t["share_posts"], num(lang, r.Posts))
	if r.AutoDelete > 0 {
		posts = fmt.Sprintf(t["share_posts_up"], num(lang, r.Posts))
	}
	s := fmt.Sprintf(t["share_text"], r.Year, num(lang, r.NewFollowers), num(lang, r.FavsReceived), num(lang, r.BoostsReceived), posts)
	// one link per line: two addresses in a row read as one
	if page != "" {
		s += "\n\n" + fmt.Sprintf(t["share_page"], page)
	}
	return s + "\n\n" + fmt.Sprintf(t["share_make"], base)
}

// num: 4912 → "4.912" in pt, "4,912" in en.
func num(lang string, n int64) string {
	sep := ","
	if lang == "pt" {
		sep = "."
	}
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

var months = map[string][]string{
	"pt": {"janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"},
	"en": {"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
}

func monthName(lang, m string) string {
	i, err := strconv.Atoi(m)
	if err != nil || i < 1 || i > 12 {
		return m
	}
	return months[lang][i-1]
}

func day(lang string, t time.Time) string {
	t = t.In(zone)
	if lang == "pt" {
		return fmt.Sprintf("%d de %s", t.Day(), months["pt"][t.Month()-1])
	}
	return fmt.Sprintf("%s %d", months["en"][t.Month()-1], t.Day())
}

// dayName: a BusiestDay name (2006-01-02, São Paulo) as day() writes it.
func dayName(lang, d string) string {
	t, err := time.ParseInLocation(time.DateOnly, d, zone)
	if err != nil {
		return d
	}
	return day(lang, t)
}

func stamp(lang string, t time.Time) string {
	t = t.In(zone)
	if lang == "pt" {
		return t.Format("02/01/2006 15:04")
	}
	return t.Format("2006-01-02 15:04")
}

// shortcode: a custom emoji in a display name (":python:"), which ano can't draw.
var shortcode = regexp.MustCompile(`:[A-Za-z0-9_]*[A-Za-z_][A-Za-z0-9_]*:`)

// displayName: a person's name without custom emoji shortcodes, spaces folded; their
// username when nothing is left.
func displayName(p person) string {
	n := strings.Join(strings.Fields(shortcode.ReplaceAllString(p.Name, " ")), " ")
	if n == "" {
		user, _, _ := strings.Cut(p.Acct, "@")
		return user
	}
	return n
}

func initial(s string) string {
	for _, r := range s {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// postArgs and personArgs carry the page along into the "post" and "person" blocks.
type postBlock struct {
	P     page
	Post  *post
	Label string
	Kind  string // favs | boosts | date: which number leads
}

type personBlock struct {
	P      page
	Person *person
	Label  string
	Kind   string // local | remote
}

func postArgs(p page, x *post, label, kind string) postBlock { return postBlock{p, x, label, kind} }
func personArgs(p page, x *person, label, kind string) personBlock {
	return personBlock{p, x, label, kind}
}

var funcs = template.FuncMap{"num": num, "month": monthName, "day": day, "dayName": dayName, "stamp": stamp, "initial": initial, "name": displayName,
	"inc": func(i int) int { return i + 1 }, "contains": strings.Contains,
	"postArgs": postArgs, "personArgs": personArgs}
