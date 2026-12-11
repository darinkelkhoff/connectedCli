package podsearch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestParseTranscriptSegments(t *testing.T) {
	data, _ := os.ReadFile("testdata/episode_page.html")
	segs := parseTranscript(string(data))
	if len(segs) == 0 {
		t.Fatal("expected transcript segments")
	}
	if segs[0].Text == "" {
		t.Errorf("segment text empty: %+v", segs[0])
	}
	// Text should be clean prose, not play-control glyphs or raw entities.
	if strings.ContainsAny(segs[0].Text, "◼►") || strings.Contains(segs[0].Text, "&#") {
		t.Errorf("segment text not cleaned: %q", segs[0].Text)
	}
}

func TestTextInRange(t *testing.T) {
	segs := []Segment{
		{Seconds: 0, Text: "a"},
		{Seconds: 60, Text: "b"},
		{Seconds: 120, Text: "c"},
	}
	got := TextInRange(segs, 60, 119)
	if got != "b" {
		t.Errorf("expected 'b', got %q", got)
	}
}

func TestEpisodeNumberFromListing(t *testing.T) {
	data, _ := os.ReadFile("testdata/show_listing.html")
	m := parseShowListing(string(data))
	if len(m) == 0 {
		t.Fatal("expected ep#->id map")
	}
	// Verified pair from the fixture: episode 601 -> internal id 7950.
	if m[601] != 7950 {
		t.Errorf("expected 601->7950, got %d", m[601])
	}
}

func TestFirstListedEpisodeIsNewest(t *testing.T) {
	data, _ := os.ReadFile("testdata/show_listing.html")
	// Listing is newest-first; fixture's top entry is 601.
	if got := firstListedEpisode(string(data)); got != 601 {
		t.Errorf("expected newest 601, got %d", got)
	}
}

func TestCurrentTranscriptAndListing(t *testing.T) {
	segs := parseTranscript(`<p id="29" data-end="59"><a class="t" href="#29">0:00:29</a> It&#39;s the Annies.</p>`)
	if len(segs) != 1 || segs[0].Text != "It's the Annies." {
		t.Fatalf("timestamp leaked into prose: %+v", segs)
	}
	listing := `<li><a href="/episodes/7881/">583: The 2025 Annies</a></li>`
	if got := parseShowListing(listing)[583]; got != 7881 {
		t.Errorf("current listing ID = %d", got)
	}
	if got := firstListedEpisode(listing); got != 583 {
		t.Errorf("newest = %d", got)
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInternalIDResolvesUnnumberedTitleFromFeed(t *testing.T) {
	old := http.DefaultClient
	defer func() { http.DefaultClient = old }()
	http.DefaultClient = &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.String() {
		case BaseURL + "/shows/17/":
			body = `<a href="/episodes/7881/">583: The 2025 Annies</a><a href="/episodes/6769/">The 2022 Annies: A Lot of Mercenaries</a>`
		case "https://relay.fm/connected/feed":
			body = `<rss xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><item><title>The 2022 Annies: A Lot of Mercenaries</title><itunes:episode>430</itunes:episode></item></channel></rss>`
		default:
			t.Fatalf("unexpected URL: %s", r.URL)
			return nil, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	id, err := InternalID(context.Background(), 430)
	if err != nil || id != 6769 {
		t.Fatalf("id=%d, err=%v", id, err)
	}
	_, err = InternalID(context.Background(), 999)
	var missing *NoTranscriptError
	if !errors.As(err, &missing) || missing.Newest != 583 {
		t.Fatalf("expected latest-transcript fallback info, got %v", err)
	}
}
