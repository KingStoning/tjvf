package node

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrBadCursor 表示游标无法解析。
var ErrBadCursor = errors.New("invalid cursor")

// Sort 按展示分组顺序、名称自然序、ID 排序，保证翻页稳定。
func Sort(nodes []Node, groupRank map[string]int) {
	slices.SortFunc(nodes, func(a, b Node) int { return compareKey(keyOf(a, groupRank), keyOf(b, groupRank)) })
}

type sortKey struct {
	Rank int    `json:"g"`
	Name string `json:"n"`
	ID   string `json:"i"`
}

func keyOf(n Node, rank map[string]int) sortKey {
	best := len(rank)
	for _, g := range n.Groups {
		if r, ok := rank[g.ID]; ok && r < best {
			best = r
		}
	}
	return sortKey{best, n.Name, n.ID}
}

func compareKey(a, b sortKey) int {
	return cmp.Or(cmp.Compare(a.Rank, b.Rank), naturalCompare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
}

// Page 返回游标之后的一页及下一页游标。设备增减不影响已翻过的位置。
func Page(nodes []Node, groupRank map[string]int, cursor string, limit int) ([]Node, string, error) {
	start := 0
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			return nil, "", ErrBadCursor
		}
		var after sortKey
		if err := json.Unmarshal(raw, &after); err != nil || after.ID == "" {
			return nil, "", ErrBadCursor
		}
		for start < len(nodes) && compareKey(keyOf(nodes[start], groupRank), after) <= 0 {
			start++
		}
	}
	end := min(start+limit, len(nodes))
	page := nodes[start:end]
	if end == len(nodes) || len(page) == 0 {
		return page, "", nil
	}
	raw, err := json.Marshal(keyOf(page[len(page)-1], groupRank))
	if err != nil {
		return nil, "", err
	}
	return page, base64.RawURLEncoding.EncodeToString(raw), nil
}

// naturalCompare 让“旧机 2”排在“旧机 10”之前，不区分大小写。
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		da, ra := digits(a)
		db, rb := digits(b)
		if da != "" && db != "" {
			na, nb := strings.TrimLeft(da, "0"), strings.TrimLeft(db, "0")
			if c := cmp.Or(cmp.Compare(len(na), len(nb)), cmp.Compare(na, nb)); c != 0 {
				return c
			}
			a, b = ra, rb
			continue
		}
		r1, s1 := utf8.DecodeRuneInString(a)
		r2, s2 := utf8.DecodeRuneInString(b)
		// 只有大小写不同时继续比较后面的内容，否则顺序不满足传递性，翻页会遗漏或重复。
		if c := cmp.Compare(unicode.ToLower(r1), unicode.ToLower(r2)); c != 0 {
			return c
		}
		a, b = a[s1:], b[s2:]
	}
	return cmp.Compare(len(a), len(b))
}

func digits(s string) (string, string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}
