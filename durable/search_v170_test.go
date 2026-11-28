package durable

import (
	"reflect"
	"testing"
)

// TestV170SearchUnicodeTokens translates the portable assertions in pi v1.7.0
// packages/durable/test/search.test.ts. JavaScript's Intl.Segmenter dictionary
// behaviour is observable through the public ranker and the package tokenizer.
func TestV170SearchUnicodeTokens(t *testing.T) {
	vectors := []struct {
		input string
		want  []string
	}{
		{"搜索仓库问题", []string{"搜索", "仓库", "问题"}},
		{"文書を検索", []string{"文書", "を", "検索"}},
		{"문서 검색", []string{"문서", "검색"}},
		{"ค้นหาเอกสาร", []string{"ค้นหา", "เอกสาร"}},
		{"Поиск документов", []string{"поиск", "документов"}},
		{"البحث عن الملفات", []string{"البحث", "عن", "الملفات"}},
		{"फ़ाइल खोजें", []string{"फ़ाइल", "खोजें"}},
		{"Éléments cafés", []string{"éléments", "cafés"}},
		{"搜索GitHub_repoIssues résumé cafés", []string{"搜索", "git", "hub", "repo", "issue", "résumé", "cafés"}},
		{"CAFÉ cafe\u0301", []string{"café", "café"}},
	}
	for _, tc := range vectors {
		t.Run(tc.input, func(t *testing.T) {
			if got := searchTokens(tc.input); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("tokens=%q want %q", got, tc.want)
			}
		})
	}
}

func TestV170SearchUnicodeRanking(t *testing.T) {
	base := []SearchDocument{{"github", "List issues in a repository."}}
	vectors := []struct {
		text, query string
	}{
		{"搜索仓库问题", "问题"},
		{"文書を検索", "検索"},
		{"문서 검색", "검색"},
		{"ค้นหาเอกสาร", "เอกสาร"},
		{"Поиск документов", "документов"},
		{"البحث عن الملفات", "الملفات"},
		{"फ़ाइल खोजें", "खोजें"},
		{"Rechercher un café", "cafe\u0301"},
	}
	for _, tc := range vectors {
		t.Run(tc.text, func(t *testing.T) {
			docs := append(append([]SearchDocument{}, base...), SearchDocument{"localized", tc.text})
			got := RankDocuments(tc.query, docs, 8)
			if len(got) != 1 || got[0].ID != "localized" {
				t.Fatalf("ranking=%v want localized", got)
			}
		})
	}
	for _, query := range []string{"kubernetes", "the", "未知"} {
		if got := RankDocuments(query, base, 8); len(got) != 0 {
			t.Fatalf("empty ranking for %q=%v", query, got)
		}
	}
}
