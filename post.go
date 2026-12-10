package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Posting the card to the instance (decision 0006). Signing in never keeps a token
// (decision 0004), so posting asks for one of its own, only when the person clicks: a
// second app on the instance with the scopes profile, write:media and write:statuses.
//
//  1. POST /card/post: the browser sends the card it drew (PNG). The server keeps it in
//     memory for a few minutes with the post's text and description, made here from the
//     stored report, never from the browser, and sends the browser to the instance.
//  2. GET /card/callback: the instance sends the person back with a code. The pending post
//     is taken out (it can be used once), the code becomes a token, the token's account
//     must be the signed-in one, the image goes up with its description, the post goes out
//     and the token is revoked. Nothing of it is written anywhere.

const (
	postScopes  = "profile write:media write:statuses"
	pendingTTL  = 10 * time.Minute
	maxCard     = 3 << 20  // the card's PNG is 2400×1350; a few hundred KB in practice
	maxPending  = 24 << 20 // bytes of cards waiting at once: the pod has 128 MiB
	cardW       = 1200 * 2
	cardH       = 675 * 2
	maxAltChars = 1500 // Mastodon's default limit for a description
	postBudget  = 25 * time.Second
)

var visibilities = map[string]bool{"public": true, "unlisted": true, "private": true}

type pendingPost struct {
	user       string // lowercase username of who asked
	year       int
	image      []byte
	text, alt  string
	lang       string
	visibility string
	verifier   string // PKCE
	idem       string // Idempotency-Key of the post
	expires    time.Time
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand doesn't fail on supported systems
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *server) canPost() bool { return s.cfg.postClientID != "" && s.cfg.postClientSecret != "" }

func (s *server) postCallback() string { return s.cfg.baseURL + "/card/callback" }

// takePending removes and returns the pending post of a state, if it is still good.
func (s *server) takePending(state string) (pendingPost, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[state]
	delete(s.pending, state)
	return p, ok && s.now().Before(p.expires)
}

// handleCardPost keeps the card and sends the browser to the instance to authorize.
func (s *server) handleCardPost(w http.ResponseWriter, r *http.Request) {
	if !s.canPost() {
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxCard+64<<10)
	if err := r.ParseMultipartForm(maxCard + 64<<10); err != nil { // #nosec G120 -- the body is capped by MaxBytesReader just above
		s.renderError(w, r, http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll() //nolint:errcheck // temp files, if any
	if _, ok := s.user(r); !ok {
		s.renderError(w, r, http.StatusUnauthorized)
		return
	}
	a, ok := s.signedIn(w, r, true)
	if !ok {
		return
	}
	year, ok := pickYear(r.FormValue("y"), s.years(a))
	vis := r.FormValue("visibility")
	if !ok || !visibilities[vis] {
		s.renderError(w, r, http.StatusBadRequest)
		return
	}
	img, err := readCard(r)
	if err != nil {
		log.Printf("card from %d: %v", a.ID, err)
		s.renderError(w, r, http.StatusBadRequest)
		return
	}
	rep, found, err := s.st.get(a.ID, year)
	if err != nil || !found {
		if err != nil {
			log.Printf("reading report %d/%d: %v", a.ID, year, err)
		}
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	lang := s.language(w, r)
	t := translations[lang]
	c := newCard(t, lang, rep, a.Username, instanceHost(s.cfg.instance), strings.TrimPrefix(s.cfg.baseURL, "https://"), s.cfg.baseURL, s.publicURL(a.ID, a.Username, year), s.cfg.hashtag)
	p := pendingPost{user: strings.ToLower(a.Username), year: year, image: img, text: c.Text, alt: clipRunes(c.Alt, maxAltChars),
		lang: lang, visibility: vis, verifier: randomString(32), idem: randomString(16), expires: s.now().Add(pendingTTL)}
	state := randomString(32)

	s.mu.Lock()
	held := 0
	for k, v := range s.pending { // expired ones, and an earlier click of the same person
		if !s.now().Before(v.expires) || v.user == p.user {
			delete(s.pending, k)
			continue
		}
		held += len(v.image)
	}
	full := held+len(img) > maxPending
	if !full {
		s.pending[state] = p
	}
	s.mu.Unlock()
	if full {
		s.renderError(w, r, http.StatusTooManyRequests)
		return
	}

	sum := sha256.Sum256([]byte(p.verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {s.cfg.postClientID},
		"redirect_uri":          {s.postCallback()},
		"scope":                 {postScopes},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"lang":                  {lang},
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]string{"go": s.cfg.instance + "/oauth/authorize?" + q.Encode()}) //nolint:errcheck // the client went away
}

// readCard: the uploaded card, which must be a PNG of the card's size.
func readCard(r *http.Request) ([]byte, error) {
	f, _, err := r.FormFile("image")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxCard+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxCard {
		return nil, errors.New("too big")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("not a PNG: %w", err)
	}
	if cfg.Width != cardW || cfg.Height != cardH {
		return nil, fmt.Errorf("size %dx%d", cfg.Width, cfg.Height)
	}
	return b, nil
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// handleCardCallback posts the card once the person authorized it on the instance.
func (s *server) handleCardCallback(w http.ResponseWriter, r *http.Request) {
	if !s.canPost() {
		s.renderError(w, r, http.StatusNotFound)
		return
	}
	q := r.URL.Query()
	p, ok := s.takePending(q.Get("state"))
	if !ok {
		http.Redirect(w, r, "/?card=expired", http.StatusSeeOther)
		return
	}
	back := "/?y=" + strconv.Itoa(p.year) + "&card="
	if name, signed := s.user(r); !signed || !strings.EqualFold(name, p.user) {
		s.renderError(w, r, http.StatusForbidden)
		return
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		http.Redirect(w, r, back+"cancelled", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), postBudget)
	defer cancel()
	m := mastodon{base: s.cfg.instance, http: s.http}
	token, err := m.exchange(ctx, s.cfg.postClientID, s.cfg.postClientSecret, s.postCallback(), q.Get("code"), p.verifier)
	if err != nil {
		log.Printf("card post of %s: token: %v", p.user, err)
		http.Redirect(w, r, back+"failed", http.StatusSeeOther)
		return
	}
	defer m.revoke(s.cfg.postClientID, s.cfg.postClientSecret, token)
	link, err := m.postCard(ctx, token, p)
	if errors.Is(err, errOtherAccount) {
		log.Printf("card post of %s: authorized with another account", p.user)
		http.Redirect(w, r, back+"other", http.StatusSeeOther)
		return
	}
	if err != nil {
		log.Printf("card post of %s: %v", p.user, err)
		http.Redirect(w, r, back+"failed", http.StatusSeeOther)
		return
	}
	log.Printf("card posted by %s (%d)", p.user, p.year)
	if strings.HasPrefix(link, s.cfg.instance+"/") {
		http.Redirect(w, r, link, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"posted", http.StatusSeeOther)
}

var errOtherAccount = errors.New("token of another account")

// mastodon: the few calls posting needs, with the token of one request.
type mastodon struct {
	base string
	http *http.Client
}

func (m mastodon) exchange(ctx context.Context, id, secret, redirect, code, verifier string) (string, error) {
	var out struct {
		AccessToken string `json:"access_token"`
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {id}, "client_secret": {secret},
		"redirect_uri": {redirect}, "code_verifier": {verifier}, "scope": {postScopes}}
	if _, err := m.do(ctx, http.MethodPost, "/oauth/token", "", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), nil, &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", errors.New("empty token")
	}
	return out.AccessToken, nil
}

// revoke runs after the request may have ended, so on its own short context.
func (m mastodon) revoke(id, secret, token string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	form := url.Values{"client_id": {id}, "client_secret": {secret}, "token": {token}}
	if _, err := m.do(ctx, http.MethodPost, "/oauth/revoke", "", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), nil, nil); err != nil {
		log.Printf("card post: revoke: %v", err)
	}
}

func (m mastodon) postCard(ctx context.Context, token string, p pendingPost) (string, error) {
	var me struct {
		Username string `json:"username"`
		Acct     string `json:"acct"`
	}
	if _, err := m.do(ctx, http.MethodGet, "/api/v1/accounts/verify_credentials", token, "", nil, nil, &me); err != nil {
		return "", fmt.Errorf("verify_credentials: %w", err)
	}
	if strings.Contains(me.Acct, "@") || !strings.EqualFold(me.Username, p.user) {
		return "", errOtherAccount
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", fmt.Sprintf("ano-%d.png", p.year))
	if err != nil {
		return "", err
	}
	fw.Write(p.image)                   //nolint:errcheck // a bytes.Buffer
	mw.WriteField("description", p.alt) //nolint:errcheck // a bytes.Buffer
	mw.Close()                          //nolint:errcheck // a bytes.Buffer
	var media struct {
		ID  string  `json:"id"`
		URL *string `json:"url"`
	}
	code, err := m.do(ctx, http.MethodPost, "/api/v2/media", token, mw.FormDataContentType(), &body, nil, &media)
	if err != nil {
		return "", fmt.Errorf("media: %w", err)
	}
	if media.ID == "" || strings.ContainsAny(media.ID, "/?#") {
		return "", errors.New("media: no id")
	}
	// 202: still being processed (then 206 on GET); the post can't carry it until a 200.
	for i := 0; code != http.StatusOK; i++ {
		if i == 15 {
			return "", errors.New("media: still processing")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
		if code, err = m.do(ctx, http.MethodGet, "/api/v1/media/"+media.ID, token, "", nil, nil, &media); err != nil {
			return "", fmt.Errorf("media status: %w", err)
		}
	}

	form := url.Values{"status": {p.text}, "media_ids[]": {media.ID}, "visibility": {p.visibility}, "language": {p.lang}}
	var st struct {
		URL string `json:"url"`
	}
	// The same key twice is one post, should anything send it again.
	if _, err := m.do(ctx, http.MethodPost, "/api/v1/statuses", token, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()),
		map[string]string{"Idempotency-Key": p.idem}, &st); err != nil {
		return "", fmt.Errorf("status: %w", err)
	}
	return st.URL, nil
}

// do calls the instance; the answer is read up to 1 MiB. A status outside 2xx is an error
// that names only the status (never the body, which could echo the request).
func (m mastodon) do(ctx context.Context, method, path, token, ctype string, body io.Reader, header map[string]string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, m.base+path, body)
	if err != nil {
		return 0, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	res, err := m.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return res.StatusCode, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return res.StatusCode, fmt.Errorf("%s %s: %d", method, path, res.StatusCode)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return res.StatusCode, fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	return res.StatusCode, nil
}
