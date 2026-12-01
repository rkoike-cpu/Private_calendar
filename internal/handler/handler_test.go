package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"personal-calendar/internal/auth"
)

// fakeViewerStore はDBを使わずに auth.ViewerStore を模倣するテスト用の実装。
type fakeViewerStore struct {
	sessions map[string]bool
}

func (f *fakeViewerStore) SaveViewerSession(id string) error {
	f.sessions[id] = true
	return nil
}

func (f *fakeViewerStore) DeleteViewerSession(id string) error {
	delete(f.sessions, id)
	return nil
}

func (f *fakeViewerStore) ViewerSessionExists(id string) (bool, error) {
	return f.sessions[id], nil
}

// newTestRouter は、ログインとログアウトだけを試すためのルーターを作る。
// 他のサービスは呼ばれないため nil で組み立てる。
func newTestRouter() http.Handler {
	store := &fakeViewerStore{sessions: make(map[string]bool)}
	viewerSvc := auth.NewViewerService("correct-horse", store)
	return NewRouter(viewerSvc, nil, nil, nil, nil)
}

// ログインは、Next.jsが読み替えた先(/login)と、ALBがそのまま送ってくる形(/api/login)の
// どちらでも受け付ける。
func TestLoginRoutes(t *testing.T) {
	router := newTestRouter()

	for _, path := range []string{"/login", "/api/login"} {
		t.Run(path, func(t *testing.T) {
			form := url.Values{"password": {"correct-horse"}}
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusFound {
				t.Fatalf("expected redirect (302), got %d", rec.Code)
			}
		})
	}
}

// ログアウトも同じく、/logout と /api/logout のどちらでも受け付ける。
func TestLogoutRoutes(t *testing.T) {
	router := newTestRouter()

	for _, path := range []string{"/logout", "/api/logout"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("expected 204, got %d", rec.Code)
			}
		})
	}
}
