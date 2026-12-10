package main

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// The public page: a report its owner chose to show at /@username (decision 0005). It is
// found in ano's own store, so a visitor never reaches the instance's database except to
// check, at most once an hour, that the account still exists. It carries the person's
// numbers, their open posts, hashtags, busiest month and day and the card: never anyone
// else (no "interacted most", no "talked to you most").

func publicPath(username string, year int) string {
	return "/@" + username + "?y=" + strconv.Itoa(year)
}

// publicURL: the public page of this year if it is on, "" if not (or if that can't be read:
// the post then just leaves the link out).
func (s *server) publicURL(id int64, username string, year int) string {
	ys, err := s.st.publicYears(id)
	if err != nil {
		log.Printf("public years of %d: %v", id, err)
		return ""
	}
	if !slices.Contains(ys, year) {
		return ""
	}
	return s.cfg.baseURL + publicPath(username, year)
}

// handlePublic turns the public page of a year on or off. Only for a report that exists.
func (s *server) handlePublic(w http.ResponseWriter, r *http.Request) {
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
	year, ok := pickYear(r.PostForm.Get("y"), s.years(a))
	if !ok {
		s.renderError(w, r, http.StatusBadRequest)
		return
	}
	on := r.PostForm.Get("on") == "1"
	if on {
		if _, found, err := s.st.get(a.ID, year); err != nil || !found {
			if err != nil {
				log.Printf("reading report %d/%d: %v", a.ID, year, err)
			}
			s.renderError(w, r, http.StatusBadRequest)
			return
		}
	}
	if err := s.st.setPublic(a.ID, year, a.Username, on, s.now()); err != nil {
		log.Printf("public %d/%d: %v", a.ID, year, err)
		s.renderError(w, r, http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/?y="+strconv.Itoa(year), http.StatusSeeOther)
}

// handlePublicPage shows /@username, the newest public year or ?y=.
func (s *server) handlePublicPage(w http.ResponseWriter, r *http.Request, name string) {
	if name == "" || len(name) > 64 || strings.ContainsAny(name, "@/") {
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	id, ys, err := s.st.publicByName(name)
	if err != nil {
		log.Printf("public page %q: %v", name, err)
		s.renderError(w, r, http.StatusInternalServerError)
		return
	}
	if id == 0 || len(ys) == 0 {
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	year, ok := pickYear(r.URL.Query().Get("y"), ys)
	if !ok {
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	// A suspended or deleted account loses its page (remembered for accountTTL).
	a, err := s.lookup(r.Context(), name, false)
	if errors.Is(err, errNoAccount) || (err == nil && a.ID != id) {
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("account %s: %v", name, err)
		s.renderError(w, r, http.StatusServiceUnavailable)
		return
	}
	rep, found, err := s.st.get(id, year)
	if err != nil || !found {
		if err != nil {
			log.Printf("reading report %d/%d: %v", id, year, err)
		}
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	p := s.newPage(w, r)
	if u, ok := s.user(r); ok {
		p.User = u // the sign-out button; the page is the same for everyone
		p.CSRF = s.csrf(w, r)
	}
	p.Public, p.Owner, p.Year, p.Years = true, a.Username, year, ys
	pub := publicView(rep)
	p.Report = &pub
	c := newCard(p.T, p.Lang, pub, a.Username, p.Instance, strings.TrimPrefix(s.cfg.baseURL, "https://"), s.cfg.baseURL, s.cfg.baseURL+publicPath(a.Username, year), s.cfg.hashtag)
	p.Card = &c
	s.render(w, http.StatusOK, "report.html", p)
}

// publicView: what of a report may be public. No one else, and only posts and hashtags
// from a report that knew to leave local-only posts out.
func publicView(r report) report {
	r.TopLocal, r.TopRemote, r.Talkers = nil, nil, nil
	open := func(p *post) *post {
		if p == nil || !p.Open {
			return nil
		}
		return p
	}
	r.TopFav, r.TopBoost, r.FirstPost = open(r.TopFav), open(r.TopBoost), open(r.FirstPost)
	if !r.Open { // made before local-only posts were left out: their hashtags may count them
		r.Hashtag, r.Hashtags = nil, nil
	}
	return r
}
