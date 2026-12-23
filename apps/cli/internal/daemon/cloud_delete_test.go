package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDeleteCloudReplay(t *testing.T) {
	var gotPath, gotAuth, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotMethod = r.URL.Path, r.Header.Get("Authorization"), r.Method
		w.WriteHeader(200)
	}))
	defer srv.Close()
	if err := DeleteCloudReplay(context.Background(), srv.URL+"/", "tok", "abc"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != "DELETE" || gotPath != "/api/replays/abc" || gotAuth != "Bearer tok" {
		t.Fatalf("got %s %s %s", gotMethod, gotPath, gotAuth)
	}
	if err := DeleteCloudReplay(context.Background(), srv.URL, "tok", ""); err == nil {
		t.Fatal("expected error for empty id")
	}
}
