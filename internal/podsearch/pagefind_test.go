package podsearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

func TestSearchPagefindFetchesOnlyRelevantChunks(t *testing.T) {
	encode := func(v any) []byte {
		b, err := cbor.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return append([]byte("pagefind_dcd"), b...)
	}
	meta := encode([]any{"1.6.0", []any{[]any{"zz_episode", 100, ""}}, []any{[]any{"anda", "another", "zz_1d38234"}, []any{"vision", "z", "unused"}}, []any{}, []any{}, []any{}})
	index := encode([]any{[]any{[]any{"annies", []any{[]any{0, []int{-25, 8}, []any{}}}, []any{}}}})
	fragment := []byte(`pagefind_dcd{"url":"/episodes/7881/","meta":{"title":"583: The 2025 Annies"},"anchors":[{"id":"0","location":0,"text":"Hello"},{"id":"29","location":5,"text":"Today is the Annies"}]}`)
	requests := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		switch r.URL.Path {
		case "/pagefind/show-17/pagefind-entry.json":
			fmt.Fprint(w, `{"version":"1.6.0","languages":{"zz":{"hash":"zz_test"}}}`)
		case "/pagefind/show-17/pagefind.zz_test.pf_meta":
			w.Write(meta)
		case "/pagefind/show-17/index/zz_1d38234.pf_index":
			w.Write(index)
		default:
			if strings.HasPrefix(r.URL.Path, "/pagefind/show-17/fragment/") {
				w.Write(fragment)
			} else {
				t.Errorf("unexpected download: %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}
	}))
	defer server.Close()
	cache := t.TempDir()
	c := pagefindClient{baseURL: server.URL, cacheDir: cache}
	hits, err := c.search(context.Background(), "annies", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].EpisodeNumber != 583 || !strings.Contains(strings.ToLower(hits[0].Snippet), "annies") {
		t.Fatalf("unexpected hits: %+v", hits)
	}
	if !strings.HasSuffix(hits[0].URL, "/episodes/7881/#29") {
		t.Errorf("bad timestamp URL: %s", hits[0].URL)
	}
	if _, err = c.search(context.Background(), "annies", 1); err != nil {
		t.Fatal(err)
	}
	for path, n := range requests {
		if !strings.HasSuffix(path, "pagefind-entry.json") && n != 1 {
			t.Errorf("immutable resource downloaded %d times: %s", n, path)
		}
	}
	files, _ := filepath.Glob(filepath.Join(cache, "*"))
	if len(files) < 3 {
		t.Error("expected cached metadata, index and fragment")
	}
}

func TestQueryTerms(t *testing.T) {
	for _, tc := range []struct {
		q      string
		phrase bool
		terms  string
	}{{"Vision Pro", false, "vision,pro"}, {`"vision pro"`, true, "vision,pro"}, {" ", false, ""}} {
		terms, phrase := queryTerms(tc.q)
		if strings.Join(terms, ",") != tc.terms || phrase != tc.phrase {
			t.Errorf("%q: %v %v", tc.q, terms, phrase)
		}
	}
}

func TestPagefindRejectsCorruptData(t *testing.T) {
	var out any
	for _, b := range [][]byte{[]byte("<html>error</html>"), []byte("pagefind_dcdinvalid")} {
		data, err := decodePagefind(b)
		if err == nil {
			err = decodeCBOR(data, &out)
		}
		if err == nil {
			t.Error("expected corrupt resource error")
		}
	}
}

func TestFragmentHitsPreserveZeroTimestamp(t *testing.T) {
	var f pagefindFragment
	if err := json.Unmarshal([]byte(`{"url":"/episodes/7881/","meta":{"title":"583: The 2025 Annies"},"anchors":[{"id":"0","location":0,"text":"Annies begin here"}]}`), &f); err != nil {
		t.Fatal(err)
	}
	hits := fragmentHits("https://example.com", f, map[int]bool{0: true})
	if len(hits) != 1 || hits[0].Seconds != 0 || hits[0].Time != "00:00:00" {
		t.Fatalf("bad hits: %+v", hits)
	}
}

func TestPagefindPhraseAndPrefixQueries(t *testing.T) {
	encode := func(v any) []byte {
		b, e := cbor.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return append([]byte("pagefind_dcd"), b...)
	}
	meta := encode([]any{"1.6.0", []any{[]any{"ep", 10, ""}}, []any{[]any{"a", "z", "words"}}, []any{}, []any{}, []any{}})
	index := encode([]any{[]any{
		[]any{"vision", []any{[]any{0, []int{-25, 0, 5}, []any{}}}, []any{}},
		[]any{"pro", []any{[]any{0, []int{-25, 1, 7}, []any{}}}, []any{}},
	}})
	fragment := []byte(`pagefind_dcd{"url":"/episodes/7881/","meta":{"title":"583: Test"},"anchors":[{"id":"0","location":0,"text":"Vision Pro"},{"id":"29","location":5,"text":"vision is very pro"}]}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "pagefind-entry.json"):
			fmt.Fprint(w, `{"version":"1.6.0","languages":{"zz":{"hash":"meta"}}}`)
		case strings.HasSuffix(r.URL.Path, ".pf_meta"):
			w.Write(meta)
		case strings.HasSuffix(r.URL.Path, ".pf_index"):
			w.Write(index)
		case strings.HasSuffix(r.URL.Path, ".pf_fragment"):
			w.Write(fragment)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := pagefindClient{baseURL: server.URL}
	for _, tc := range []struct {
		q string
		n int
	}{{`"vision pro"`, 1}, {"vis pr", 2}, {"vision missing", 0}, {"", 0}} {
		hits, err := c.search(context.Background(), tc.q, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != tc.n {
			t.Errorf("%s: got %d hits, want %d", tc.q, len(hits), tc.n)
		}
	}
}
