package helpers

import (
	"net/http"
	"strconv"
	"strings"
)

const (
	DefaultPage     = 1
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// ListParams holds validated pagination, sorting, and filter parameters per SRS 8.1 and FR-GEN-01.
type ListParams struct {
	Page     int
	PageSize int
	Offset   int
	SortExpr string // resolved from an explicit SQL column allow-list (never raw user input)
	SortDir  string // ASC | DESC
	Search   string
}

// PagedResult wraps list responses with a total count per SRS 8.1.
type PagedResult[T any] struct {
	Items    []T `json:"items"`
	Total    int `json:"total"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
}

// ParseListParams parses page, pageSize, sort, and q safely using an explicit SQL column allow-list.
func ParseListParams(r *http.Request, allowedSorts map[string]string, defaultSortKey string) ListParams {
	q := r.URL.Query()

	page := DefaultPage
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			page = n
		}
	}

	pageSize := DefaultPageSize
	if raw := strings.TrimSpace(q.Get("pageSize")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			pageSize = n
		}
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}

	sortKey := strings.TrimSpace(q.Get("sort"))
	sortDir := "ASC"
	if strings.HasPrefix(sortKey, "-") {
		sortDir = "DESC"
		sortKey = strings.TrimPrefix(sortKey, "-")
	} else if dir := strings.ToUpper(strings.TrimSpace(q.Get("order"))); dir == "DESC" {
		sortDir = "DESC"
	}

	sortExpr, ok := allowedSorts[sortKey]
	if !ok {
		sortExpr = allowedSorts[defaultSortKey]
	}

	return ListParams{
		Page:     page,
		PageSize: pageSize,
		Offset:   (page - 1) * pageSize,
		SortExpr: sortExpr,
		SortDir:  sortDir,
		Search:   strings.TrimSpace(q.Get("q")),
	}
}
