package helpers

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseListParamsAllowListAndBounds(t *testing.T) {
	allowed := map[string]string{
		"name":      "name",
		"createdAt": "created_at",
	}

	req := httptest.NewRequest(http.MethodGet, "/?page=2&pageSize=500&sort=-createdAt&q=%20odo%20", nil)
	lp := ParseListParams(req, allowed, "name")
	if lp.Page != 2 || lp.PageSize != MaxPageSize || lp.Offset != 100 {
		t.Fatalf("unexpected pagination bounds: %+v", lp)
	}
	if lp.SortExpr != "created_at" || lp.SortDir != "DESC" || lp.Search != "odo" {
		t.Fatalf("unexpected sort/search: %+v", lp)
	}

	// SQL injection attempt falls back to safe default column
	req = httptest.NewRequest(http.MethodGet, "/?sort=name;DROP%20TABLE%20users", nil)
	lp = ParseListParams(req, allowed, "name")
	if lp.SortExpr != "name" || lp.SortDir != "ASC" {
		t.Fatalf("unsafe sort expression leaked: %+v", lp)
	}
}
