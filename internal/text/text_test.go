package text

import (
	"reflect"
	"strings"
	"testing"
)

func TestLexemes(t *testing.T) {
	for in, want := range map[string][]string{
		"http_client_pool":  {"http_client_pool", "http", "client", "pool"},
		"검색 순위":             {"검색", "순위"},
		"데이터베이스":            {"데이", "이터", "터베", "베이", "이스"},
		"Postgres에서":        {"postgres", "에서"},
		"検索エンジン":            {"検索", "索エ", "エン", "ンジ", "ジン"},
		"v1.2.3, done.":     {"v1.2.3", "v1", "done"},
		"Überprüfung":       {"überprüfung"},
		"the the":           {"the"},
		"\"quote\" OR NEAR": {"quote", "or", "near"},
	} {
		if got := Lexemes(in); !reflect.DeepEqual(got, want) {
			t.Errorf("Lexemes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChunksKeepHeadingPathAndFences(t *testing.T) {
	long := strings.Repeat("line of code\n\n", 200)
	got := Chunks("# A\nintro\n## B\n```\n# not a heading\n" + long + "```\n# C\nend")
	if len(got) != 3 || got[0].HeadingPath != "A" || got[1].HeadingPath != "A > B" || got[2].HeadingPath != "C" {
		t.Fatalf("got %d chunks: %.300v", len(got), got)
	}
}

func TestSectionsEndAtTheNextPeer(t *testing.T) {
	md := "# T\n## A\na\n### A1\nx\n## B\nb\n"
	s := Sections(md)
	if got := md[s[1].Start:s[1].End]; got != "## A\na\n### A1\nx\n" {
		t.Errorf("section A = %q", got)
	}
	if s[2].Path != "T > A > A1" {
		t.Errorf("path = %q", s[2].Path)
	}
}

func TestTitleAndLinks(t *testing.T) {
	if got := Title("---\ntitle: \"Real\"\n---\n# Other"); got != "Real" {
		t.Errorf("title = %q", got)
	}
	wiki, rel := Links("[[a|label]] [[b#part]] `[[code]]` [x](../r/c.md#s) [y](https://e.com/d.md)\n```\n[[fence]]\n```\n")
	if !reflect.DeepEqual(wiki, []string{"a", "b"}) || !reflect.DeepEqual(rel, []string{"../r/c.md"}) {
		t.Errorf("links = %q %q", wiki, rel)
	}
}

func TestSnippetCentresOnTheTerm(t *testing.T) {
	got := Snippet(strings.Repeat("가나 ", 300)+"needle "+strings.Repeat("다라 ", 300), "where is the needle", 100)
	if !strings.Contains(got, "needle") || len([]rune(got)) > 102 {
		t.Errorf("snippet = %q", got)
	}
}
