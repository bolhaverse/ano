package main

import (
	"encoding/json"
	"html"
	"net/url"
	"strings"
	"testing"
	"time"
)

func cardReport() report {
	d := time.Date(2026, 3, 1, 12, 0, 0, 0, zone)
	return report{Year: 2026, Generated: d, Posts: 729, FavsReceived: 821, BoostsReceived: 194, NewFollowers: 312, NewFollowing: 48, AutoDelete: 14,
		TopFav:       &post{Text: "my own words", Favs: 87, Boosts: 23, Date: d},
		FirstPost:    &post{Date: time.Date(2026, 1, 1, 9, 0, 0, 0, zone)},
		TopLocal:     &person{Acct: "maria", Name: "Maria Secret"},
		TopRemote:    &person{Acct: "joao@else.example", Name: "João Secret"},
		Hashtag:      &count{Name: "bolha", Count: 9},
		BusiestMonth: &count{Name: "3", Count: 80}}
}

// The card carries the person's own numbers and post, never anyone else (rule 0).
func TestCardIsTheirsOnly(t *testing.T) {
	for _, lang := range []string{"pt", "en"} {
		c := newCard(translations[lang], lang, cardReport(), "guto", "bolha.us", "ano.bolha.us", "https://ano.bolha.us", "", "MeuAnoNaBolha")
		b, _ := json.Marshal(c)
		s := string(b)
		for _, bad := range []string{"maria", "Maria", "joao", "João", "%!"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s card has %q: %s", lang, bad, s)
			}
		}
		for _, want := range []string{"729", "821", "194", "312", "48", "my own words", "#bolha", "@guto"} {
			if !strings.Contains(c.Alt+strings.Join(c.Foot, ""), strings.TrimPrefix(want, "@")) && !strings.Contains(s, want) {
				t.Errorf("%s card lacks %q", lang, want)
			}
		}
		if !strings.Contains(c.Alt, "my own words") || !strings.Contains(c.Alt, "729") || strings.Contains(c.Alt, "%!") {
			t.Errorf("%s alt: %s", lang, c.Alt)
		}
		if !strings.HasSuffix(c.Text, " #MeuAnoNaBolha") || len(c.Foot) != 2 || c.File != "ano-2026-guto.png" {
			t.Errorf("%s text/foot/file: %q %q %q", lang, c.Text, c.Foot, c.File)
		}
	}
}

// A post with a content warning shows the warning on the card and in its description.
func TestCardKeepsTheWarning(t *testing.T) {
	r := cardReport()
	r.TopFav = &post{Text: "hidden words", Warning: "spoilers", Favs: 3}
	r.AutoDelete = 0
	c := newCard(translations["pt"], "pt", r, "guto", "bolha.us", "ano.bolha.us", "https://ano.bolha.us", "", "")
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), "hidden words") || !strings.Contains(c.Quote.Text, "spoilers") || !strings.Contains(c.Alt, "spoilers") {
		t.Errorf("warned post: %s", b)
	}
	if strings.Contains(c.Text, "#") || len(c.Foot) != 1 {
		t.Errorf("no hashtag, no auto delete: %q %q", c.Text, c.Foot)
	}
}

// The report page carries the card's data and its script, and the share link the hashtag.
func TestReportHasTheCard(t *testing.T) {
	ts, _ := testApp(t, "bolha")
	post_(t, ts.URL+"/generate", url.Values{"y": {"2026"}}, "X-Test-User", "guto")
	_, body := get(t, ts.URL+"/?lang=pt", "X-Test-User", "guto")
	body = html.UnescapeString(body)
	for _, want := range []string{`<script type="application/json" id="card-data">{`, `/assets/ano-card.js`, `id="card"`, `"alt":"Card do`} {
		if !strings.Contains(body, want) {
			t.Errorf("report page lacks %q", want)
		}
	}
	i := strings.Index(body, `id="card-data">`)
	j := strings.Index(body[i:], "</script>")
	if data := body[i : i+j]; strings.Contains(data, "Maria Secret") {
		t.Errorf("card data names someone else")
	}
}

func TestHashtagConfig(t *testing.T) {
	setRequired(t)
	for v, ok := range map[string]bool{"": true, "#MeuAnoNaBolha": true, "ano_2026": true, "two words": false, "a#b": false, "x<y": false} {
		t.Setenv("ANO_HASHTAG", v)
		c, err := loadConfig()
		if (err == nil) != ok {
			t.Errorf("ANO_HASHTAG=%q: %v", v, err)
		}
		if ok && strings.HasPrefix(c.hashtag, "#") {
			t.Errorf("ANO_HASHTAG=%q kept the #", v)
		}
	}
}
