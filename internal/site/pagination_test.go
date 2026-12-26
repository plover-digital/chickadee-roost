package site

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func repositoryPage(first, last, total int) string {
	var rows []string
	for id := first; id <= last; id++ {
		rows = append(rows, fmt.Sprintf(`{"id":%d,"full_name":"tester/repo%d","permissions":{"admin":%t}}`, id, id, id != 132))
	}
	return fmt.Sprintf(`{"total_count":%d,"repositories":[%s]}`, total, strings.Join(rows, ","))
}

func TestAllRepositoriesPagination(t *testing.T) {
	s := fixture(t)
	v := session{User: User{7, "tester"}, Token: "fixture", CSRF: "csrf", Expires: time.Now().Add(time.Hour)}
	s.sessions["session"] = v
	second := repositoryPage(101, 133, 133)
	s.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("missing token")
		}
		switch r.URL.RequestURI() {
		case "/user/installations?per_page=100":
			return response(`{"total_count":1,"installations":[{"id":8,"app_id":42,"repository_selection":"all","account":{"id":7,"login":"tester","type":"User"},"permissions":{"administration":"write"}}]}`), nil
		case "/user/installations/8/repositories?per_page=100&page=1":
			return response(repositoryPage(1, 100, 133)), nil
		case "/user/installations/8/repositories?per_page=100&page=2":
			return response(second), nil
		default:
			t.Fatalf("unexpected URL %s", r.URL)
			return nil, nil
		}
	})
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://chickadee.run")
		req.AddCookie(&http.Cookie{Name: "__Host-chickadee-session", Value: "session"})
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	dashboard := request("GET", "/dashboard", "").Body.String()
	if !strings.Contains(dashboard, "tester/repo133") || strings.Contains(dashboard, "tester/repo132") {
		t.Fatal("wrong dashboard choices")
	}
	if r := request("POST", "/enroll", "csrf=csrf&installation_id=8&repository_id=133"); r.Code != 303 || len(s.enrollments) != 1 || s.enrollments[0].Repository.ID != 133 {
		t.Fatalf("enrollment failed: %d", r.Code)
	}
	v.AgentRepositories = map[int64]bool{132: true, 133: true}
	choices, err := s.choices(t.Context(), v)
	if err != nil || len(choices) != 1 || choices[0].Repository.ID != 133 {
		t.Fatal("agent scope or admin check failed", err)
	}
	for _, second = range []string{"invalid", repositoryPage(101, 132, 133), repositoryPage(100, 132, 133), repositoryPage(101, 134, 134)} {
		if got, err := s.choices(t.Context(), s.sessions["session"]); err == nil || got != nil {
			t.Fatal("accepted partial inventory")
		}
	}
}

func TestLargeRepositoryInventory(t *testing.T) {
	s := fixture(t)
	v := session{User: User{7, "tester"}, Token: "fixture", CSRF: "csrf", Expires: time.Now().Add(time.Hour)}
	s.sessions["session"] = v
	const total = 1101
	s.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/user/installations" {
			return response(`{"total_count":1,"installations":[{"id":8,"app_id":42,"account":{"id":7,"login":"tester","type":"User"},"permissions":{"administration":"write"}}]}`), nil
		}
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil || page < 1 || page > 12 {
			t.Fatal("unexpected repository page")
		}
		return response(repositoryPage(100*(page-1)+1, min(100*page, total), total)), nil
	})
	choices, err := s.choices(t.Context(), v)
	if err != nil || len(choices) != total-1 || choices[len(choices)-1].Repository.ID != total {
		t.Fatal("missing later choices", err)
	}
	req := httptest.NewRequest("POST", "/enroll", strings.NewReader("csrf=csrf&installation_id=8&repository_id=1101"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://chickadee.run")
	req.AddCookie(&http.Cookie{Name: "__Host-chickadee-session", Value: "session"})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != 303 || len(s.enrollments) != 1 || s.enrollments[0].Repository.ID != total {
		t.Fatal("late enrollment failed", rec.Code)
	}
	remaining := len(repositoryPage(1, 100, total))
	if got, err := s.installationRepositories(t.Context(), v.Token, 8, &remaining); err != errRepositoryLimit || got != nil {
		t.Fatal("accepted partial inventory on budget exhaustion", err)
	}
}

func TestLargeAllRepositoryUsage(t *testing.T) {
	now := time.Now()
	a := AccountUsage{ObservedAt: now, InstallationID: 8, AccountID: 7, AccountType: "Organization", RepositorySelection: "all"}
	for id := int64(1); id <= 1101; id++ {
		a.RepositoryIDs = append(a.RepositoryIDs, id)
	}
	if !validAccountUsage([]AccountUsage{a}, now) {
		t.Fatal("all repositories rejected")
	}
	a.RepositorySelection = ""
	if validAccountUsage([]AccountUsage{a}, now) {
		t.Fatal("explicit selection limit lost")
	}
}
