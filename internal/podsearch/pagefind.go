package podsearch

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/fxamacker/cbor/v2"
)

// Pagefind 1.6 stores its metadata and word postings as gzip-compressed CBOR
// arrays. Content-addressed resources are immutable and can be cached safely.
type pfPage struct {
	_         struct{} `cbor:",toarray"`
	Hash      string
	WordCount uint32
	Group     string
}
type pfChunk struct {
	_    struct{} `cbor:",toarray"`
	From string
	To   string
	Hash string
}
type pfMeta struct {
	_       struct{} `cbor:",toarray"`
	Version string
	Pages   []pfPage
	Chunks  []pfChunk
	Filters cbor.RawMessage
	Sorts   cbor.RawMessage
	Fields  cbor.RawMessage
}
type pfPosting struct {
	_         struct{} `cbor:",toarray"`
	Page      uint32
	Positions []int
	Meta      cbor.RawMessage
}
type pfWord struct {
	_        struct{} `cbor:",toarray"`
	Word     string
	Pages    []pfPosting
	Variants cbor.RawMessage
}
type pfIndex struct {
	_     struct{} `cbor:",toarray"`
	Words []pfWord
}
type pagefindFragment struct {
	URL  string `json:"url"`
	Meta struct {
		Title string `json:"title"`
	} `json:"meta"`
	Anchors []struct {
		ID       string `json:"id"`
		Location int    `json:"location"`
		Text     string `json:"text"`
	} `json:"anchors"`
}
type pagefindClient struct{ baseURL, cacheDir string }

func decodeCBOR(data []byte, out any) error { return cbor.Unmarshal(data, out) }
func decodePagefind(data []byte) ([]byte, error) {
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer r.Close()
		data, err = io.ReadAll(io.LimitReader(r, 32<<20))
		if err != nil {
			return nil, err
		}
	}
	if !bytes.HasPrefix(data, []byte("pagefind_dcd")) {
		return nil, fmt.Errorf("invalid Pagefind resource signature")
	}
	return data[12:], nil
}

var resourceName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func (c pagefindClient) resource(ctx context.Context, kind, hash, ext string) ([]byte, error) {
	if !resourceName.MatchString(hash) {
		return nil, fmt.Errorf("invalid Pagefind resource hash")
	}
	name := hash + ext
	cache := filepath.Join(c.cacheDir, name)
	if c.cacheDir != "" {
		if b, err := os.ReadFile(cache); err == nil {
			if decoded, err := decodePagefind(b); err == nil {
				return decoded, nil
			}
		}
	}
	b, err := getBody(ctx, c.baseURL+"/pagefind/show-17/"+kind+name)
	if err != nil {
		return nil, err
	}
	decoded, err := decodePagefind(b)
	if err != nil {
		return nil, err
	}
	if c.cacheDir != "" && os.MkdirAll(c.cacheDir, 0700) == nil {
		if f, e := os.CreateTemp(c.cacheDir, ".pagefind-*"); e == nil {
			tmp := f.Name()
			_, e = f.Write(b)
			closeErr := f.Close()
			if e == nil && closeErr == nil {
				_ = os.Rename(tmp, cache)
			}
			_ = os.Remove(tmp)
		}
	}
	return decoded, nil
}

var queryWordRE = regexp.MustCompile(`[\pL\pN_]+`)

func queryTerms(q string) ([]string, bool) {
	q = strings.TrimSpace(q)
	phrase := len(q) >= 2 && q[0] == '"' && q[len(q)-1] == '"'
	return queryWordRE.FindAllString(strings.ToLower(q), -1), phrase
}

func (c pagefindClient) search(ctx context.Context, query string, limit int) ([]Hit, error) {
	terms, phrase := queryTerms(query)
	if len(terms) == 0 {
		return []Hit{}, nil
	}
	body, err := getBody(ctx, c.baseURL+"/pagefind/show-17/pagefind-entry.json")
	if err != nil {
		return nil, err
	}
	var entry struct {
		Version   string `json:"version"`
		Languages map[string]struct {
			Hash string `json:"hash"`
		} `json:"languages"`
	}
	if err = json.Unmarshal(body, &entry); err != nil {
		return nil, fmt.Errorf("Pagefind entry: %w", err)
	}
	lang, ok := entry.Languages["zz"]
	if !ok || !strings.HasPrefix(entry.Version, "1.6.") {
		return nil, fmt.Errorf("unsupported Pagefind index version/language: %s", entry.Version)
	}
	data, err := c.resource(ctx, "pagefind.", lang.Hash, ".pf_meta")
	if err != nil {
		return nil, err
	}
	var meta pfMeta
	if err = decodeCBOR(data, &meta); err != nil {
		return nil, fmt.Errorf("Pagefind metadata: %w", err)
	}
	postings := make([]map[int]map[int]bool, len(terms))
	for i := range postings {
		postings[i] = map[int]map[int]bool{}
	}
	loaded := map[string]bool{}
	for _, term := range terms {
		for _, chunk := range meta.Chunks {
			upper := term + "\U0010ffff"
			if phrase {
				upper = term
			}
			if chunk.To < term || chunk.From > upper || loaded[chunk.Hash] {
				continue
			}
			loaded[chunk.Hash] = true
			b, e := c.resource(ctx, "index/", chunk.Hash, ".pf_index")
			if e != nil {
				return nil, e
			}
			var index pfIndex
			if e = decodeCBOR(b, &index); e != nil {
				return nil, fmt.Errorf("Pagefind index: %w", e)
			}
			for _, word := range index.Words {
				for ti, t := range terms {
					if (phrase && word.Word != t) || (!phrase && !strings.HasPrefix(word.Word, t)) {
						continue
					}
					page := 0
					for _, posting := range word.Pages {
						page += int(posting.Page)
						if page >= len(meta.Pages) {
							return nil, fmt.Errorf("invalid Pagefind page number %d", page)
						}
						if postings[ti][page] == nil {
							postings[ti][page] = map[int]bool{}
						}
						position := 0
						for _, delta := range posting.Positions {
							if delta < 0 {
								position = 0
								continue
							}
							position += delta
							postings[ti][page][position] = true
						}
					}
				}
			}
		}
	}
	candidates := []int{}
	matches := map[int]map[int]bool{}
	for page, positions := range postings[0] {
		all := true
		for _, p := range postings[1:] {
			if len(p[page]) == 0 {
				all = false
				break
			}
		}
		if !all {
			continue
		}
		matched := map[int]bool{}
		if phrase {
			for start := range positions {
				yes := true
				for i := 1; i < len(terms); i++ {
					if !postings[i][page][start+i] {
						yes = false
						break
					}
				}
				if yes {
					matched[start] = true
				}
			}
		} else {
			for _, p := range postings {
				for loc := range p[page] {
					matched[loc] = true
				}
			}
		}
		if len(matched) > 0 {
			candidates = append(candidates, page)
			matches[page] = matched
		}
	}
	sort.Ints(candidates)
	hits := []Hit{}
	for _, page := range candidates {
		p := meta.Pages[page]
		hash := p.Hash
		if p.Group != "" {
			hash = p.Group
		}
		b, e := c.resource(ctx, "fragment/", hash, ".pf_fragment")
		if e != nil {
			return nil, e
		}
		if p.Group != "" {
			var group map[string]json.RawMessage
			if e = json.Unmarshal(b, &group); e != nil {
				return nil, e
			}
			b = group[p.Hash]
		}
		var fragment pagefindFragment
		if e = json.Unmarshal(b, &fragment); e != nil {
			return nil, fmt.Errorf("Pagefind fragment: %w", e)
		}
		hits = append(hits, fragmentHits(c.baseURL, fragment, matches[page])...)
		if limit > 0 && len(hits) >= limit {
			return hits[:limit], nil
		}
	}
	return hits, nil
}

var episodePathRE = regexp.MustCompile(`^/episodes/(\d+)/?$`)
var episodeTitleRE = regexp.MustCompile(`^(\d+):\s*(.*)$`)

func fragmentHits(base string, f pagefindFragment, positions map[int]bool) []Hit {
	path := episodePathRE.FindStringSubmatch(f.URL)
	if path == nil {
		return nil
	}
	id, _ := strconv.Atoi(path[1])
	num, title := 0, f.Meta.Title
	if m := episodeTitleRE.FindStringSubmatch(title); m != nil {
		num, _ = strconv.Atoi(m[1])
		if num >= 1900 && num <= 2100 {
			num = 0
		} else {
			title = m[2]
		}
	}
	hits := []Hit{}
	for i, a := range f.Anchors {
		end := int(^uint(0) >> 1)
		if i+1 < len(f.Anchors) {
			end = f.Anchors[i+1].Location
		}
		found := false
		for pos := range positions {
			if pos >= a.Location && pos < end {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		sec, err := strconv.Atoi(a.ID)
		if err != nil {
			continue
		}
		hits = append(hits, Hit{EpisodeInternalID: id, EpisodeNumber: num, EpisodeTitle: title, Seconds: sec, Time: fmt.Sprintf("%02d:%02d:%02d", sec/3600, sec/60%60, sec%60), Snippet: a.Text, URL: fmt.Sprintf("%s/episodes/%d/#%d", base, id, sec)})
	}
	return hits
}
