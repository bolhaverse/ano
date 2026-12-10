package main

import (
	"fmt"
	"strings"
	"time"
)

// The share card: a picture of the person's own numbers, drawn in the browser
// (assets/ano-card.js) from this data, with its description (alt text) and the post text.
// Only what is theirs goes in: no one else's name, as in the share text (AGENTS.md rule 0).

type cardStat struct {
	Value string `json:"v"`
	Label string `json:"l"`
}

// cardChip: Before + Value (bold) + After, one line of the card.
type cardChip struct {
	Before string `json:"a"`
	Value  string `json:"b"`
	After  string `json:"c"`
}

type cardQuote struct {
	Label  string `json:"label"`
	Favs   string `json:"favs"`
	Boosts string `json:"boosts"`
	Text   string `json:"text"`
}

type card struct {
	Kicker string     `json:"kicker"`
	TitleA string     `json:"title_a"`
	TitleB string     `json:"title_b"`
	Acct   string     `json:"acct"`
	Stats  []cardStat `json:"stats"`
	Chips  []cardChip `json:"chips"`
	Quote  *cardQuote `json:"quote,omitempty"`
	URL    string     `json:"url"`
	Foot   []string   `json:"foot"`
	Alt    string     `json:"alt"`
	Text   string     `json:"text"` // the post that goes with it
	File   string     `json:"file"` // download name
}

// chip splits a "%s" text around its value.
func chip(format, value string) cardChip {
	before, after, _ := strings.Cut(format, "%s")
	return cardChip{Before: before, Value: value, After: after}
}

// newCard: the card for one report. user is the local username, host the instance's host,
// site this app's host, hashtag the instance's tag for it (may be empty).
// page is the address of the public page of this year, or "" when it is off: the post invites
// people to it then.
func newCard(t map[string]string, lang string, r report, user, host, site, base, page, hashtag string) card {
	n := func(v int64) string { return num(lang, v) }
	c := card{
		Kicker: fmt.Sprintf("%s · %d", host, r.Year),
		TitleA: t["card_title"], TitleB: t["report_b"],
		Acct: "@" + user,
		// followers first: with automated post deletion the post count says little
		Stats: []cardStat{
			{n(r.NewFollowers), t["card_followers"]}, {n(r.NewFollowing), t["card_following"]},
			{n(r.FavsReceived), t["card_favs"]}, {n(r.BoostsReceived), t["card_boosts"]},
		},
		URL:  site,
		File: fmt.Sprintf("ano-%d-%s.png", r.Year, user),
		Text: shareText(t, lang, r, base, page),
	}
	alt := []string{fmt.Sprintf(t["alt_intro"], site, user, r.Year),
		fmt.Sprintf(t["alt_numbers"], n(r.NewFollowers), n(r.NewFollowing), n(r.FavsReceived), n(r.BoostsReceived))}
	// the posts: "no ar desde" the oldest one left when the account deletes old posts
	since := r.AutoDelete > 0 && r.FirstPost != nil
	if since {
		d := shortDay(lang, r.FirstPost.Date)
		c.Chips = append(c.Chips, cardChip{Value: fmt.Sprintf(t["card_posts_n"], n(r.Posts)), After: fmt.Sprintf(t["card_posts_since"], d)})
		alt = append(alt, fmt.Sprintf(t["alt_posts_since"], n(r.Posts), d, r.AutoDelete))
	} else {
		c.Chips = append(c.Chips, cardChip{Value: fmt.Sprintf(t["card_posts_n"], n(r.Posts)), After: t["card_posts_year"]})
		alt = append(alt, fmt.Sprintf(t["alt_posts_year"], n(r.Posts)))
	}
	if r.BusiestMonth != nil {
		m := monthName(lang, r.BusiestMonth.Name)
		c.Chips = append(c.Chips, chip(t["card_month"], m))
		alt = append(alt, fmt.Sprintf(t["alt_month"], m))
	}
	if r.BusiestDay != nil {
		k := n(r.BusiestDay.Count)
		c.Chips = append(c.Chips, cardChip{Before: t["card_day"], Value: shortDayName(lang, r.BusiestDay.Name), After: fmt.Sprintf(t["card_day_posts"], k)})
		alt = append(alt, fmt.Sprintf(t["alt_day"], dayName(lang, r.BusiestDay.Name), k))
	}
	if r.Hashtag != nil {
		c.Chips = append(c.Chips, chip(t["card_hashtag"], "#"+r.Hashtag.Name))
		alt = append(alt, fmt.Sprintf(t["alt_hashtag"], r.Hashtag.Name))
	}
	if r.FirstPost != nil && !since {
		c.Chips = append(c.Chips, chip(t["card_first"], shortDay(lang, r.FirstPost.Date)))
		alt = append(alt, fmt.Sprintf(t["alt_first"], day(lang, r.FirstPost.Date)))
	}
	if p := r.TopFav; p != nil {
		q := &cardQuote{Label: t["card_top"] + " · " + shortDay(lang, p.Date), Favs: n(p.Favs), Boosts: n(p.Boosts), Text: p.Text}
		if p.Warning != "" { // a warned post shows the warning only, here too
			q.Text = fmt.Sprintf(t["cw"], p.Warning)
			alt = append(alt, fmt.Sprintf(t["alt_top_cw"], day(lang, p.Date), q.Favs, q.Boosts, p.Warning))
		} else {
			alt = append(alt, fmt.Sprintf(t["alt_top"], day(lang, p.Date), q.Favs, q.Boosts, p.Text))
		}
		c.Quote = q
	}
	c.Foot = []string{fmt.Sprintf(t["card_made"], day(lang, r.Generated))}
	if r.AutoDelete > 0 {
		c.Foot = append(c.Foot, fmt.Sprintf(t["card_autodel"], r.AutoDelete))
	}
	c.Alt = strings.Join(alt, " ")
	if hashtag != "" {
		c.Text += " #" + hashtag
	}
	return c
}

// shortDay: 2/1 in pt, Jan 2 in en; the card has little room.
func shortDay(lang string, t time.Time) string {
	t = t.In(zone)
	if lang == "pt" {
		return fmt.Sprintf("%d/%d", t.Day(), t.Month())
	}
	return fmt.Sprintf("%s %d", months["en"][t.Month()-1][:3], t.Day())
}

func shortDayName(lang, d string) string {
	t, err := time.ParseInLocation(time.DateOnly, d, zone)
	if err != nil {
		return d
	}
	return shortDay(lang, t)
}
