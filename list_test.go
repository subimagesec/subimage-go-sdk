package subimage_test

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/subimagesec/subimage-go-sdk"
)

// scopesOf serves a list of so many scopes, and at most longest of them at once.
func scopesOf(total, longest int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		var items []string
		for i := offset; i < min(total, offset+min(limit, longest)); i++ {
			items = append(items, fmt.Sprintf(`{"scope_id":"scope-%d"}`, i))
		}
		answer(200, fmt.Sprintf(`{"items":[%s],"total_count":%d}`, strings.Join(items, ","), total))(w, r)
	}
}

func scopeIDs(scopes []subimage.Scope) []string {
	var ids []string
	for _, scope := range scopes {
		ids = append(ids, scope.ID)
	}
	return ids
}

func queries(tenant *tenant) []string {
	var queries []string
	for _, call := range tenant.received() {
		queries = append(queries, call.query)
	}
	return queries
}

func TestListReadsEveryPage(t *testing.T) {
	for name, test := range map[string]struct {
		total, longest int
		params         *subimage.ScopeListParams
		first, count   int
		queries        []string
	}{
		"without parameters": {3, 1000, nil, 0, 3, []string{"limit=1000"}},
		"empty list":         {0, 1000, nil, 0, 0, []string{"limit=1000"}},
		"pages of the caller's size": {
			5, 1000, &subimage.ScopeListParams{Limit: 2}, 0, 5,
			[]string{"limit=2", "limit=2&offset=2", "limit=2&offset=4"},
		},
		"from the caller's offset": {
			5, 1000, &subimage.ScopeListParams{Limit: 2, Offset: 2}, 2, 3,
			[]string{"limit=2&offset=2", "limit=2&offset=4"},
		},
		// A page can have fewer items than the limit and not be the last one.
		"short pages": {
			5, 3, nil, 0, 5,
			[]string{"limit=1000", "limit=1000&offset=3"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, scopesOf(test.total, test.longest))

				scopes, err := subimage.Collect(tenant.client(t).Scopes.List(t.Context(), test.params))

				if err != nil {
					t.Fatal(err)
				}
				var want []string
				for i := range test.count {
					want = append(want, fmt.Sprintf("scope-%d", test.first+i))
				}
				if got := scopeIDs(scopes); !slices.Equal(got, want) {
					t.Errorf("scopes = %v, want %v", got, want)
				}
				if got := queries(tenant); !slices.Equal(got, test.queries) {
					t.Errorf("queries = %q, want %q", got, test.queries)
				}
			})
		})
	}
}

func TestListCanBeReadTwice(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, scopesOf(3, 1000))
		params := &subimage.ScopeListParams{Limit: 2}
		list := tenant.client(t).Scopes.List(t.Context(), params)
		params.Limit = 1 // The list has the parameters that it was made with.

		for range 2 {
			scopes, err := subimage.Collect(list)
			if err != nil || len(scopes) != 3 {
				t.Errorf("read %d scopes with the error %v, want 3", len(scopes), err)
			}
		}

		if got, want := queries(tenant), []string{"limit=2", "limit=2&offset=2", "limit=2", "limit=2&offset=2"}; !slices.Equal(got, want) {
			t.Errorf("queries = %q, want %q", got, want)
		}
	})
}

func TestListStopsWithTheCaller(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, scopesOf(5, 1000))

		for scope, err := range tenant.client(t).Scopes.List(t.Context(), &subimage.ScopeListParams{Limit: 1}) {
			if err != nil {
				t.Fatal(err)
			}
			if scope.ID == "scope-1" {
				break
			}
		}

		if got := len(tenant.received()); got != 2 {
			t.Errorf("sent %d requests, want 2", got)
		}
	})
}

func TestListEndsAtAnError(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, scopesOf(5, 1000), refuse(403, "forbidden"))
		list := tenant.client(t).Scopes.List(t.Context(), &subimage.ScopeListParams{Limit: 2})
		var steps []string

		for scope, err := range list {
			steps = append(steps, scope.ID+code(err))
		}

		if want := []string{"scope-0", "scope-1", "forbidden"}; !slices.Equal(steps, want) {
			t.Errorf("the loop got %q, want %q", steps, want)
		}
	})
}

func TestCollectReturnsNoPartOfAList(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, scopesOf(5, 1000), refuse(403, "forbidden"))

		scopes, err := subimage.Collect(tenant.client(t).Scopes.List(t.Context(), &subimage.ScopeListParams{Limit: 2}))

		if scopes != nil || code(err) != "forbidden" {
			t.Errorf("Collect returned %v and %v, want only the error", scopes, err)
		}
	})
}

// Findings have no total, so only an empty page ends the list.
func TestListWithoutATotal(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t,
			answer(200, `{"items":[{"id":"1"},{"id":"2"}],"limit":500,"offset":0}`),
			answer(200, `{"items":[{"id":"3"}],"limit":500,"offset":2}`),
			answer(200, `{"items":[],"limit":500,"offset":3}`))

		findings, err := subimage.Collect(tenant.client(t).Findings.List(t.Context(), "rule-1", nil))

		if err != nil || len(findings) != 3 {
			t.Errorf("read %d findings with the error %v, want 3", len(findings), err)
		}
		if got, want := queries(tenant), []string{"limit=500", "limit=500&offset=2", "limit=500&offset=3"}; !slices.Equal(got, want) {
			t.Errorf("queries = %q, want %q", got, want)
		}
	})
}

func TestListByCursor(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t,
			answer(200, `{"items":[{"event_id":"1"}],"limit":1000,"next_cursor":"a b"}`),
			// An empty page isn't the end if there is a cursor.
			answer(200, `{"items":[],"limit":1000,"next_cursor":"c"}`),
			answer(200, `{"items":[{"event_id":"2"}],"limit":1000,"next_cursor":null}`))

		events, err := subimage.Collect(tenant.client(t).AuditEvents.List(t.Context(), &subimage.AuditEventListParams{ActorEmail: "a@example.com"}))

		if err != nil || len(events) != 2 || events[1].ID != "2" {
			t.Errorf("events = %v with the error %v, want 1 and 2", events, err)
		}
		want := []string{"actor_email=a%40example.com&limit=1000", "actor_email=a%40example.com&cursor=a+b&limit=1000", "actor_email=a%40example.com&cursor=c&limit=1000"}
		if got := queries(tenant); !slices.Equal(got, want) {
			t.Errorf("queries = %q, want %q", got, want)
		}
	})
}

func TestListByCursorEnds(t *testing.T) {
	for name, test := range map[string]struct {
		cursors []string
		pages   int
		fails   bool
	}{
		"empty cursor":   {[]string{""}, 1, false},
		"same cursor":    {[]string{"a", "a", "a"}, 2, true},
		"earlier cursor": {[]string{"a", "b", "a", "b"}, 3, true},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				var pages []http.HandlerFunc
				for _, cursor := range test.cursors {
					pages = append(pages, answer(200, `{"items":[{"event_id":"1"}],"next_cursor":"`+cursor+`"}`))
				}
				tenant := newTenant(t, pages...)

				_, err := subimage.Collect(tenant.client(t).AuditEvents.List(t.Context(), nil))

				if got := len(tenant.received()); got != test.pages || (err != nil) != test.fails {
					t.Errorf("read %d pages with the error %v, want %d", got, err, test.pages)
				}
			})
		})
	}
}

// Between two pages, the program can reuse its parameters for another call.
func TestListKeepsItsParameters(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"items":[{"route_id":"1"}],"total_count":2}`), answer(200, `{"items":[{"route_id":"2"}],"total_count":2}`))
		params := &subimage.DestinationRouteListParams{EventKind: []subimage.DestinationEventKind{"a"}, Enabled: new(true)}

		for _, err := range tenant.client(t).DestinationRoutes.List(t.Context(), params) {
			if err != nil {
				t.Fatal(err)
			}
			params.EventKind[0], *params.Enabled = "b", false
		}

		if got := queries(tenant)[1]; !strings.Contains(got, "enabled=true&event_kind=a&") {
			t.Errorf("the second page has the query %s, want the parameters of the first one", got)
		}
	})
}

func TestListThatHasNoPages(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"items":[{"username":"a"},{"username":"b"}]}`))
		client := tenant.client(t)

		users, err := subimage.Collect(client.Neo4jUsers.List(t.Context()))
		if err != nil || len(users) != 2 || len(tenant.received()) != 1 {
			t.Errorf("read %d users in %d requests with the error %v, want 2 in one", len(users), len(tenant.received()), err)
		}

		page, err := client.Neo4jUsers.ListPage(t.Context())
		if err != nil || page.Total != 2 || len(page.Items) != 2 {
			t.Errorf("the page is %v with the error %v, want both users", page, err)
		}
	})
}

func TestListPageReadsOnePage(t *testing.T) {
	for name, test := range map[string]struct {
		body  string
		total int
	}{
		"with a total":    {`{"items":[{"id":"1"}],"total_count":7}`, 7},
		"without a total": {`{"items":[{"id":"1"}]}`, -1},
	} {
		t.Run(name, func(t *testing.T) {
			inTime(t, func(t *testing.T) {
				tenant := newTenant(t, answer(200, test.body))

				page, err := tenant.client(t).Findings.ListPage(t.Context(), "rule-1", &subimage.FindingListParams{Limit: 1, Offset: 3})

				if err != nil {
					t.Fatal(err)
				}
				if page.Total != test.total || len(page.Items) != 1 {
					t.Errorf("the page has %d items of %d, want 1 of %d", len(page.Items), page.Total, test.total)
				}
				if got, want := queries(tenant), []string{"limit=1&offset=3"}; !slices.Equal(got, want) {
					t.Errorf("queries = %q, want %q", got, want)
				}
			})
		})
	}
}

func TestPageHasTheCountsOfItsList(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"items":[],"total_count":3,"metadata":{"open_count":2,"closed_count":1}}`))

		page, err := tenant.client(t).Issues.ListPage(t.Context(), nil)

		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 3 || page.OpenCount != 2 || page.ClosedCount != 1 {
			t.Errorf("total = %d, open = %d, closed = %d, want 3, 2, 1", page.Total, page.OpenCount, page.ClosedCount)
		}
	})
}

func TestResponseWithoutAListIsAnError(t *testing.T) {
	inTime(t, func(t *testing.T) {
		tenant := newTenant(t, answer(200, `{"total_count":3}`))
		client := tenant.client(t)

		if _, err := subimage.Collect(client.Scopes.List(t.Context(), nil)); err == nil {
			t.Error("a paged list accepted a response without items")
		}
		if _, err := client.Neo4jUsers.ListPage(t.Context()); err == nil {
			t.Error("a list without pages accepted a response without items")
		}
	})
}
