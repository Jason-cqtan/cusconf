package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/cusconf/cusconf/internal/profile"
	"github.com/cusconf/cusconf/internal/store"
)

func TestDeleteProfileDeletesItsLinks(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"gone", "kept"} {
		if err := st.PutProfile(&profile.Profile{ID: id, Name: id}); err != nil {
			t.Fatal(err)
		}
		if err := st.PutToken(&store.Token{Token: "t-" + id, ProfileID: id}); err != nil {
			t.Fatal(err)
		}
	}
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", "gone")
	r := httptest.NewRequest(http.MethodDelete, "/api/profiles/gone", nil)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	(&Server{st: st}).deleteProfile(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	ts, _ := st.ListTokens()
	if len(ts) != 1 || ts[0].Token != "t-kept" {
		t.Fatalf("tokens left: %+v", ts)
	}
}
