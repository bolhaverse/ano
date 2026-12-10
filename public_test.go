package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The public page exists only while its owner wants it, and shows no one else.
func TestPublicPage(t *testing.T) {
	ts, src := testApp(t, "bolha")
	as := func(u string) []string { return []string{"X-Test-User", u} }

	if res, _ := get(t, ts.URL+"/@guto"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("no report yet: %d", res.StatusCode)
	}
	// Nothing to make public before there is a report.
	if res := post_(t, ts.URL+"/public", url.Values{"y": {"2026"}, "on": {"1"}}, as("guto")...); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("public without a report: %d", res.StatusCode)
	}
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, as("guto")...)
	if res, _ := get(t, ts.URL+"/@guto"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("made but not public: %d", res.StatusCode)
	}
	_, own := get(t, ts.URL+"/?y=2026", as("guto")...)
	if !strings.Contains(own, `action="/public"`) || !strings.Contains(own, `name="on" value="1"`) {
		t.Fatal("the owner's page has no button to make it public")
	}

	// Someone else can't make it public: the form acts on whoever is signed in.
	if res := post_(t, ts.URL+"/public", url.Values{"y": {"2026"}, "on": {"1"}}, as("other")...); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("other, with no report of their own: %d", res.StatusCode)
	}
	if res, _ := get(t, ts.URL+"/@guto"); res.StatusCode != http.StatusNotFound {
		t.Fatal("someone else turned guto's page on")
	}

	if res := post_(t, ts.URL+"/public", url.Values{"y": {"2026"}, "on": {"1"}}, as("guto")...); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("turning it on: %d", res.StatusCode)
	}
	_, own = get(t, ts.URL+"/?y=2026", as("guto")...)
	if !strings.Contains(own, "https://ano.example/@guto?y=2026") || !strings.Contains(own, `name="on" value="0"`) {
		t.Fatal("the owner's page doesn't say where the public page is, or how to take it down")
	}

	builds := src.builds
	for _, path := range []string{"/@guto", "/@GUTO?y=2026"} {
		res, body := get(t, ts.URL+path)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		for _, want := range []string{"731", "4,912", "hello", "#linux", "14"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
		// No one else, no post that wasn't chosen as open, no forms.
		for _, never := range []string{"Maria", "maria", "João", "joao", "spoiler here", "Feliz ano novo", `action="/generate"`, `action="/forget"`, `action="/public"`, "card-share", "/share?text="} {
			if strings.Contains(body, never) {
				t.Errorf("%s shows %q", path, never)
			}
		}
		if !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: no CSP", path)
		}
	}
	if src.builds != builds {
		t.Error("a visit built a report")
	}
	for _, path := range []string{"/@guto?y=2025", "/@nobody", "/@", "/@guto/x", "/@guto@else.example"} {
		if res, _ := get(t, ts.URL+path); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}

	// Off again: gone at once. On, then forget: gone too.
	post_(t, ts.URL+"/public", url.Values{"y": {"2026"}, "on": {"0"}}, as("guto")...)
	if res, _ := get(t, ts.URL+"/@guto"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("turned off but still there: %d", res.StatusCode)
	}
	post_(t, ts.URL+"/public", url.Values{"y": {"2026"}, "on": {"1"}}, as("guto")...)
	post_(t, ts.URL+"/forget", url.Values{}, as("guto")...)
	if res, _ := get(t, ts.URL+"/@guto"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("forgotten but still public: %d", res.StatusCode)
	}

}

func TestPublicViewKeepsOthersOut(t *testing.T) {
	old := publicView(report{Hashtag: &count{"secret", 1}, Hashtags: []count{{"secret", 1}}, TopFav: &post{Open: true}})
	if old.Hashtag != nil || old.Hashtags != nil {
		t.Errorf("an older report's hashtags went public: %+v", old)
	}
	r := publicView(report{Open: true, TopLocal: &person{Acct: "a"}, TopRemote: &person{Acct: "b"}, Talkers: []person{{Acct: "c"}},
		TopFav: &post{Open: true}, TopBoost: &post{}, FirstPost: &post{}})
	if r.TopLocal != nil || r.TopRemote != nil || r.Talkers != nil || r.TopFav == nil || r.TopBoost != nil || r.FirstPost != nil {
		t.Errorf("%+v", r)
	}
}

// The post (share link and card text) invites people to the public page only while it is on.
func TestShareTextLinksThePublicPage(t *testing.T) {
	ts, _ := testApp(t, "bolha")
	as := []string{"X-Test-User", "guto"}
	link := url.QueryEscape("https://ano.example/@guto?y=2026")
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, as...)
	if _, own := get(t, ts.URL+"/?y=2026", as...); strings.Contains(own, link) {
		t.Fatal("the share text links a page that isn't public")
	}
	post_(t, ts.URL+"/public", url.Values{"y": {"2026"}, "on": {"1"}}, as...)
	if _, own := get(t, ts.URL+"/?y=2026", as...); !strings.Contains(own, link) {
		t.Fatal("the share text doesn't link the public page")
	}
	post_(t, ts.URL+"/public", url.Values{"y": {"2026"}, "on": {"0"}}, as...)
	if _, own := get(t, ts.URL+"/?y=2026", as...); strings.Contains(own, link) {
		t.Fatal("the link stayed after the page went off")
	}
}
