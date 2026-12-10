package events

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCleanURL(t *testing.T) {
	ok := map[string]string{
		"https://maps.example.com/x?q=1": "https://maps.example.com/x?q=1",
		"  https://meet.example/abc  ":   "https://meet.example/abc",
		"":                               "",
	}
	for in, want := range ok {
		got, err := CleanURL("f", in)
		if err != nil || got != want {
			t.Errorf("CleanURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"http://example.com", "javascript:alert(1)", "data:text/html,x", "https://user:pw@example.com/",
		"//example.com/x", "https:///nohost", "ftp://example.com", "https://" + strings.Repeat("a", 2100) + ".com",
		"mailto:a@b.c",
	} {
		if _, err := CleanURL("f", in); err == nil {
			t.Errorf("CleanURL(%q) accepted", in)
		}
	}
}

func TestSlugs(t *testing.T) {
	cases := map[string]string{
		"Diwali Mela 2026!":      "diwali-mela-2026",
		"  Café — Jazz Night ":   "cafe-jazz-night",
		"दिवाली":                 "",
		"a--b__c":                "a-b-c",
		strings.Repeat("x", 200): strings.Repeat("x", 80),
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	for _, title := range []string{"Diwali Mela", "दिवाली", strings.Repeat("y", 300)} {
		s := NewSlug(title)
		if !SlugPattern.MatchString(s) || len(s) > 100 {
			t.Errorf("NewSlug(%q) = %q does not match the slug pattern", title, s)
		}
	}
}

func TestParseLocalAndZones(t *testing.T) {
	loc, err := LoadZone("tz", "Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseLocal("startsAt", "2026-12-20T18:30", loc)
	if err != nil || !got.Equal(time.Date(2026, 12, 20, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("ParseLocal = %v, %v", got, err)
	}
	for _, bad := range []string{"", "tomorrow", "2026-13-01T10:00", "1900-01-01T10:00"} {
		if _, err := ParseLocal("startsAt", bad, loc); err == nil {
			t.Errorf("ParseLocal(%q) accepted", bad)
		}
	}
	for _, bad := range []string{"", "Local", "Mars/Olympus", strings.Repeat("A", 80)} {
		if _, err := LoadZone("tz", bad); err == nil {
			t.Errorf("LoadZone(%q) accepted", bad)
		}
	}
}

func TestOptDistinguishesNullFromAbsent(t *testing.T) {
	var in Input
	if err := json.Unmarshal([]byte(`{"title":"X","onlineUrl":null,"capacity":5}`), &in); err != nil {
		t.Fatal(err)
	}
	if !in.Title.Set || in.Title.V != "X" || !in.OnlineURL.Set || !in.OnlineURL.Null || in.Summary.Set || in.Capacity.V != 5 {
		t.Fatalf("unexpected %+v", in)
	}
}

func TestDiffAndSnapshot(t *testing.T) {
	start := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	a := &Event{Title: "A", Status: StatusDraft, StartsAt: start, EndsAt: start.Add(time.Hour), Timezone: "Asia/Kolkata",
		DescriptionMd: "one", Venue: &Venue{Name: "Hall"}}
	b := *a
	b.Title = "B"
	b.DescriptionMd = "two"
	b.Venue = &Venue{Name: "Hall"} // same content, different pointer
	b.SoldCount = 7                // counters are not part of the log
	cs := Diff(a, &b)
	if len(cs) != 2 || cs[0].Field != "title" || cs[0].From != "A" || cs[0].To != "B" ||
		cs[1].Field != "descriptionMd" || cs[1].From != nil || cs[1].To != nil {
		t.Fatalf("diff = %+v", cs)
	}
	snap := Snapshot(&b)
	if _, ok := snap["soldCount"]; ok {
		t.Fatal("snapshot must not include seat counters")
	}
	if snap["startsAt"] != "2027-01-01T10:00:00Z" {
		t.Fatalf("snapshot startsAt = %v", snap["startsAt"])
	}
}

func TestApplyInputRules(t *testing.T) {
	base := func() *Event {
		s := time.Date(2027, 3, 1, 4, 30, 0, 0, time.UTC) // 10:00 IST
		return &Event{Title: "T", Timezone: "Asia/Kolkata", StartsAt: s, EndsAt: s.Add(2 * time.Hour), Capacity: 10, MaxPerOrder: 2, MaxPerUser: 4}
	}
	// Changing only the timezone keeps the wall-clock time.
	cur := base()
	next := *cur
	if err := applyInput(cur, &next, Input{Timezone: Opt[string]{Set: true, V: "Europe/London"}}); err != nil {
		t.Fatal(err)
	}
	if got := next.StartsAt.In(next.Location()).Format(LocalLayout); got != "2027-03-01T10:00" {
		t.Fatalf("rezoned start = %s", got)
	}
	bad := []Input{
		{PricePaise: Opt[int64]{Set: true, V: 50}},
		{PricePaise: Opt[int64]{Set: true, V: -1}},
		{Capacity: Opt[int]{Set: true, V: 0}},
		{MaxPerOrder: Opt[int]{Set: true, V: 5}}, // above maxPerUser 4
		{Title: Opt[string]{Set: true, V: "   "}},
		{Slug: Opt[string]{Set: true, V: "Bad Slug"}},
		{Slug: Opt[string]{Set: true, V: "a--b"}},
		{StartsAt: Opt[string]{Set: true, Null: true}},
		{OnlineURL: Opt[string]{Set: true, V: "http://insecure.example"}},
		{Venue: Opt[VenueInput]{Set: true, V: VenueInput{Address: "No name"}}},
	}
	for i, in := range bad {
		c := base()
		n := *c
		if err := applyInput(c, &n, in); err == nil {
			t.Errorf("case %d accepted: %+v", i, in)
		}
	}
	// Control characters are stripped from single-line text; Markdown keeps newlines.
	c := base()
	n := *c
	if err := applyInput(c, &n, Input{Title: Opt[string]{Set: true, V: "Hi\x00 there\n"}, DescriptionMd: Opt[string]{Set: true, V: "a\r\nb\x07\n\n"}}); err != nil {
		t.Fatal(err)
	}
	if n.Title != "Hi there" || n.DescriptionMd != "a\nb" {
		t.Fatalf("cleaned = %q / %q", n.Title, n.DescriptionMd)
	}
}
