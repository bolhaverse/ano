package main

import (
	"fmt"
	"strings"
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
func newCard(t map[string]string, lang string, r report, user, host, site, base, hashtag string) card {
	n := func(v int64) string { return num(lang, v) }
	c := card{
		Kicker: fmt.Sprintf("%s · %d", host, r.Year),
		TitleA: t["card_title"], TitleB: t["report_b"],
		Acct: "@" + user,
		Stats: []cardStat{
			{n(r.Posts), t["card_posts"]}, {n(r.FavsReceived), t["card_favs"]},
			{n(r.BoostsReceived), t["card_boosts"]}, {n(r.NewFollowers), t["card_followers"]},
		},
		URL:  site,
		File: fmt.Sprintf("ano-%d-%s.png", r.Year, user),
		Text: shareText(t, lang, r, base),
	}
	alt := []string{fmt.Sprintf(t["alt_intro"], site, user, r.Year),
		fmt.Sprintf(t["alt_numbers"], n(r.Posts), n(r.FavsReceived), n(r.BoostsReceived), n(r.NewFollowers))}
	if r.BusiestMonth != nil {
		m := monthName(lang, r.BusiestMonth.Name)
		c.Chips = append(c.Chips, chip(t["card_month"], m))
		alt = append(alt, fmt.Sprintf(t["alt_month"], m))
	}
	if r.BusiestDay != nil {
		d, k := dayName(lang, r.BusiestDay.Name), n(r.BusiestDay.Count)
		c.Chips = append(c.Chips, cardChip{Before: t["card_day"], Value: d, After: fmt.Sprintf(t["card_day_posts"], k)})
		alt = append(alt, fmt.Sprintf(t["alt_day"], d, k))
	}
	if r.Hashtag != nil {
		c.Chips = append(c.Chips, chip(t["card_hashtag"], "#"+r.Hashtag.Name))
		alt = append(alt, fmt.Sprintf(t["alt_hashtag"], r.Hashtag.Name))
	}
	if r.FirstPost != nil {
		d := day(lang, r.FirstPost.Date)
		c.Chips = append(c.Chips, chip(t["card_first"], d))
		alt = append(alt, fmt.Sprintf(t["alt_first"], d))
	}
	c.Chips = append(c.Chips, chip(t["card_following"], n(r.NewFollowing)))
	alt = append(alt, fmt.Sprintf(t["alt_following"], n(r.NewFollowing)))
	if p := r.TopFav; p != nil {
		q := &cardQuote{Label: t["card_top"], Favs: n(p.Favs), Boosts: n(p.Boosts), Text: p.Text}
		if p.Warning != "" { // a warned post shows the warning only, here too
			q.Text = fmt.Sprintf(t["cw"], p.Warning)
			alt = append(alt, fmt.Sprintf(t["alt_top_cw"], q.Favs, q.Boosts, p.Warning))
		} else {
			alt = append(alt, fmt.Sprintf(t["alt_top"], q.Favs, q.Boosts, p.Text))
		}
		c.Quote = q
	}
	c.Foot = []string{fmt.Sprintf(t["card_made"], day(lang, r.Generated))}
	if r.AutoDelete > 0 {
		c.Foot = append(c.Foot, t["card_autodel"])
		alt = append(alt, t["alt_autodel"])
	}
	c.Alt = strings.Join(alt, " ")
	if hashtag != "" {
		c.Text += " #" + hashtag
	}
	return c
}
