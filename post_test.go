package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// fakeInstance: the instance's OAuth and API, as far as posting the card goes.
type fakeInstance struct {
	mu         sync.Mutex
	srv        *httptest.Server
	account    string // whom verify_credentials says the token is
	challenge  string // from the authorize URL, to check the verifier
	tokens     int
	revoked    []string
	media      []string // descriptions of what was uploaded
	statuses   []url.Values
	idem       []string
	mediaPolls int
}

func newFakeInstance(t *testing.T) *fakeInstance {
	f := &fakeInstance{account: "guto"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.PostForm.Get("code") != "good" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge ||
			r.PostForm.Get("client_id") != "post-id" || r.PostForm.Get("client_secret") != "post-secret" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		f.tokens++
		json.NewEncoder(w).Encode(map[string]string{"access_token": "tok"})
	})
	mux.HandleFunc("POST /oauth/revoke", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm.Get("token"))
		f.mu.Unlock()
	})
	auth := func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer tok" }
	mux.HandleFunc("GET /api/v1/accounts/verify_credentials", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			http.Error(w, "", http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"username": f.account, "acct": f.account})
	})
	mux.HandleFunc("POST /api/v2/media", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			http.Error(w, "", http.StatusUnauthorized)
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "", http.StatusUnprocessableEntity)
			return
		}
		if _, err := png.DecodeConfig(file); err != nil {
			http.Error(w, "", http.StatusUnprocessableEntity)
			return
		}
		f.mu.Lock()
		f.media = append(f.media, r.FormValue("description"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, `{"id":"77","url":null}`)
	})
	mux.HandleFunc("GET /api/v1/media/77", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.mediaPolls++
		n := f.mediaPolls
		f.mu.Unlock()
		if n < 2 {
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, `{"id":"77","url":null}`)
			return
		}
		io.WriteString(w, `{"id":"77","url":"https://media.example/77.png"}`)
	})
	mux.HandleFunc("POST /api/v1/statuses", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			http.Error(w, "", http.StatusUnauthorized)
			return
		}
		r.ParseForm()
		f.mu.Lock()
		f.statuses = append(f.statuses, r.PostForm)
		f.idem = append(f.idem, r.Header.Get("Idempotency-Key"))
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]string{"url": f.srv.URL + "/@guto/123"})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func cardPNG(t *testing.T, w, h int) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// sendCard posts the card form as the browser does; it returns the status and the URL to authorize.
func sendCard(t *testing.T, ts *httptest.Server, user, vis string, img []byte) (int, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	mw.WriteField("y", "2026")
	mw.WriteField("visibility", vis)
	fw, _ := mw.CreateFormFile("image", "ano-2026-guto.png")
	fw.Write(img)
	mw.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/card/post", &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct{ Go string }
	if res.StatusCode == http.StatusOK {
		json.NewDecoder(res.Body).Decode(&out)
	}
	return res.StatusCode, out.Go
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func callback(t *testing.T, ts *httptest.Server, user string, q url.Values) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", ts.URL+"/card/callback?"+q.Encode(), nil)
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	res, err := noRedirect().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func TestPostTheCard(t *testing.T) {
	inst := newFakeInstance(t)
	ts, _ := testAppWith(t, "bolha", func(c *config) {
		c.instance, c.postClientID, c.postClientSecret, c.hashtag = inst.srv.URL, "post-id", "post-secret", "MeuAnoNaBolha"
	})
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	if _, page := get(t, ts.URL+"/?y=2026", "X-Test-User", "guto"); !strings.Contains(page, `id="card-post"`) {
		t.Fatal("no post button")
	}
	good := cardPNG(t, cardW, cardH)

	for _, c := range []struct {
		user, vis string
		img       []byte
		want      int
	}{
		{"", "public", good, http.StatusUnauthorized},
		{"guto", "direct", good, http.StatusBadRequest},
		{"guto", "public", cardPNG(t, 100, 100), http.StatusBadRequest},
		{"guto", "public", []byte("<svg/>"), http.StatusBadRequest},
		{"other", "public", good, http.StatusNotFound}, // no report of their own
	} {
		if code, _ := sendCard(t, ts, c.user, c.vis, c.img); code != c.want {
			t.Errorf("%s/%s: %d, want %d", c.user, c.vis, code, c.want)
		}
	}

	authorize := func() url.Values {
		code, to := sendCard(t, ts, "guto", "unlisted", good)
		if code != http.StatusOK {
			t.Fatalf("sending the card: %d", code)
		}
		u, err := url.Parse(to)
		if err != nil || !strings.HasPrefix(to, inst.srv.URL+"/oauth/authorize?") {
			t.Fatalf("authorize at %q", to)
		}
		q := u.Query()
		if q.Get("scope") != "profile write:media write:statuses" || q.Get("client_id") != "post-id" ||
			q.Get("redirect_uri") != "https://ano.example/card/callback" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
			t.Fatalf("authorize query: %v", q)
		}
		inst.mu.Lock()
		inst.challenge = q.Get("code_challenge")
		inst.mu.Unlock()
		return q
	}

	// Cancelled on the instance: nothing happens.
	q := authorize()
	if res := callback(t, ts, "guto", url.Values{"state": {q.Get("state")}, "error": {"access_denied"}}); !strings.Contains(res.Header.Get("Location"), "card=cancelled") {
		t.Errorf("cancelled: %s", res.Header.Get("Location"))
	}

	// Someone else's session can't finish it.
	q = authorize()
	if res := callback(t, ts, "other", url.Values{"state": {q.Get("state")}, "code": {"good"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("other session: %d", res.StatusCode)
	}

	// Authorized with another account on the instance: refused, token revoked.
	q = authorize()
	inst.mu.Lock()
	inst.account = "maria"
	inst.mu.Unlock()
	if res := callback(t, ts, "guto", url.Values{"state": {q.Get("state")}, "code": {"good"}}); !strings.Contains(res.Header.Get("Location"), "card=other") {
		t.Errorf("another account: %s", res.Header.Get("Location"))
	}
	inst.mu.Lock()
	inst.account = "guto"
	if len(inst.media) != 0 || len(inst.statuses) != 0 || len(inst.revoked) != 1 {
		t.Errorf("another account: media %d, statuses %d, revoked %d", len(inst.media), len(inst.statuses), len(inst.revoked))
	}
	inst.mu.Unlock()

	// The real thing.
	q = authorize()
	res := callback(t, ts, "guto", url.Values{"state": {q.Get("state")}, "code": {"good"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != inst.srv.URL+"/@guto/123" {
		t.Fatalf("posted: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	inst.mu.Lock()
	if len(inst.statuses) != 1 || len(inst.media) != 1 || len(inst.revoked) != 2 || inst.revoked[1] != "tok" || inst.idem[0] == "" {
		t.Fatalf("statuses %d, media %d, revoked %v, idempotency %q", len(inst.statuses), len(inst.media), inst.revoked, inst.idem)
	}
	st, alt := inst.statuses[0], inst.media[0]
	inst.mu.Unlock()
	if st.Get("visibility") != "unlisted" || st.Get("media_ids[]") != "77" || !strings.Contains(st.Get("status"), "731") ||
		!strings.HasSuffix(st.Get("status"), "#MeuAnoNaBolha") || !strings.Contains(alt, "731") {
		t.Errorf("status %v, alt %q", st, alt)
	}
	for _, never := range []string{"Maria", "maria", "João", "joao"} {
		if strings.Contains(st.Get("status"), never) || strings.Contains(alt, never) {
			t.Errorf("the post carries %q", never)
		}
	}

	// The same callback again (a double click, a reload): no second post.
	if res := callback(t, ts, "guto", url.Values{"state": {q.Get("state")}, "code": {"good"}}); !strings.Contains(res.Header.Get("Location"), "card=expired") {
		t.Errorf("replayed: %s", res.Header.Get("Location"))
	}
	inst.mu.Lock()
	if len(inst.statuses) != 1 {
		t.Errorf("replayed: %d statuses", len(inst.statuses))
	}
	inst.mu.Unlock()
	if res := callback(t, ts, "guto", url.Values{"state": {"made-up"}, "code": {"good"}}); !strings.Contains(res.Header.Get("Location"), "card=expired") {
		t.Errorf("unknown state: %s", res.Header.Get("Location"))
	}
}

func TestPostTheCardIsOptional(t *testing.T) {
	ts, _ := testApp(t, "bolha")
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	if _, page := get(t, ts.URL+"/?y=2026", "X-Test-User", "guto"); strings.Contains(page, `id="card-post"`) {
		t.Error("a post button without the app")
	}
	if code, _ := sendCard(t, ts, "guto", "public", cardPNG(t, cardW, cardH)); code != http.StatusNotFound {
		t.Errorf("/card/post without the app: %d", code)
	}
}
