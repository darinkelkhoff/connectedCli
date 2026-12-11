package podsearch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/darinkelkhoff/connectedCli/internal/feed"
)

const (
	BaseURL       = "https://podsearch.david-smith.org"
	ConnectedShow = 17
)

// Hit is one transcript search match.
type Hit struct {
	EpisodeInternalID int    `json:"episodeInternalId"`
	EpisodeNumber     int    `json:"episodeNumber,omitempty"`
	EpisodeTitle      string `json:"episodeTitle,omitempty"`
	Seconds           int    `json:"seconds"`
	Time              string `json:"time"`
	Snippet           string `json:"snippet"`
	URL               string `json:"url"`
}

var tagRe = regexp.MustCompile(`<[^>]+>`)
var wsRe = regexp.MustCompile(`\s+`)

// Search queries only the relevant chunks of the show's Pagefind index.
func Search(ctx context.Context, term string, limit int) ([]Hit, error) {
	cache, err := os.UserCacheDir()
	if err == nil {
		cache = filepath.Join(cache, "conctl", "pagefind")
	}
	hits, err := (pagefindClient{baseURL: BaseURL, cacheDir: cache}).search(ctx, term, limit)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	for _, h := range hits {
		if h.EpisodeNumber == 0 {
			eps, e := feed.Fetch(ctx)
			if e != nil {
				return nil, e
			}
			for i := range hits {
				if hits[i].EpisodeNumber == 0 {
					for _, ep := range eps {
						if hits[i].EpisodeTitle == ep.Title {
							hits[i].EpisodeNumber = ep.Number
							break
						}
					}
				}
			}
			break
		}
	}
	return hits, nil
}
