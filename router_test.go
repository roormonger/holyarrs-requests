package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

type reply struct {
	code int
	body string
}

// fake serves canned replies by "METHOD path" and records request bodies.
func fake(t *testing.T, replies map[string]reply) (*pluginv1.RouterConnection, map[string]string) {
	t.Helper()
	sent := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		key := r.Method + " " + r.URL.Path
		data, _ := io.ReadAll(r.Body)
		sent[key] = string(data)
		got, ok := replies[key]
		if !ok {
			got = reply{http.StatusNotFound, `{"error":"not found"}`}
		}
		w.WriteHeader(got.code)
		_, _ = io.WriteString(w, got.body)
	}))
	t.Cleanup(srv.Close)
	return &pluginv1.RouterConnection{Id: "1", BaseUrl: srv.URL + "/", ApiKey: "test-key"}, sent
}

func fulfill(conn *pluginv1.RouterConnection, desc *pluginv1.RequestDescriptor) (*pluginv1.FulfillResponse, error) {
	return (&router{}).Fulfill(context.Background(), &pluginv1.FulfillRequest{
		Request:     desc,
		Qualities:   []*pluginv1.RequestedQuality{{Id: "1080p"}},
		Connections: []*pluginv1.RouterConnection{conn},
	})
}

var movie = &pluginv1.RequestDescriptor{MediaType: "movie", ExternalIds: map[string]string{"tmdb": "693134"}, RequesterUsername: "ana"}

func TestFulfillMakesAndApproves(t *testing.T) {
	conn, sent := fake(t, map[string]reply{
		"POST /api/v1/asks":           {201, `{"ask":{"id":7,"state":"asked"}}`},
		"POST /api/v1/asks/7/approve": {200, `{"ask":{"id":7,"state":"approved","adding":true}}`},
	})
	resp, err := fulfill(conn, movie)
	if err != nil {
		t.Fatal(err)
	}
	got := resp.GetTargets()[0]
	if got.GetExternalId() != "ask:7" || got.GetStatus() != statusQueued || got.GetQuality() != "1080p" || got.GetConnectionId() != "1" {
		t.Fatalf("target = %v", got)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(sent["POST /api/v1/asks"]), &body); err != nil {
		t.Fatal(err)
	}
	if body["id"] != "tmdb:693134" || body["kind"] != "movie" || body["follow"] != false {
		t.Fatalf("ask body = %v", body)
	}
	if !strings.Contains(sent["POST /api/v1/asks/7/approve"], "Requested in Silo by ana") {
		t.Fatalf("approve body = %s", sent["POST /api/v1/asks/7/approve"])
	}
}

func TestFulfillSeriesSendsSeasons(t *testing.T) {
	conn, sent := fake(t, map[string]reply{
		"POST /api/v1/asks": {201, `{"ask":{"id":8,"state":"approved","title_id":3}}`},
	})
	_, err := fulfill(conn, &pluginv1.RequestDescriptor{MediaType: "series", ExternalIds: map[string]string{"tvdb": "121361"}, Seasons: []int32{2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := sent["POST /api/v1/asks"], `{"id":"tvdb:121361","kind":"show","seasons":[2,3],"follow":false}`; got != want {
		t.Fatalf("ask body = %s, want %s", got, want)
	}
}

func TestFulfillAlreadyInLibrary(t *testing.T) {
	conn, _ := fake(t, map[string]reply{
		"POST /api/v1/asks": {409, `{"error":"this movie is already in the Library, ready to watch","title_id":4,"ready":true}`},
	})
	resp, err := fulfill(conn, movie)
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.GetTargets()[0]; got.GetStatus() != statusCompleted || got.GetExternalId() != "title:4" {
		t.Fatalf("target = %v", got)
	}
}

func TestFulfillErrors(t *testing.T) {
	// A refusal that cannot succeed later becomes a failed target.
	conn, _ := fake(t, map[string]reply{"POST /api/v1/asks": {400, `{"error":"no such movie"}`}})
	resp, err := fulfill(conn, movie)
	if err != nil || resp.GetTargets()[0].GetStatus() != statusFailed {
		t.Fatalf("resp = %v, err = %v", resp, err)
	}
	// Anything that can be fixed or pass is an error, so Silo retries.
	for _, code := range []int{401, 403, 429, 500} {
		conn, _ := fake(t, map[string]reply{"POST /api/v1/asks": {code, `{"error":"x"}`}})
		if _, err := fulfill(conn, movie); err == nil {
			t.Fatalf("status %d: want an error", code)
		}
	}
}

func TestCheckStatus(t *testing.T) {
	conn, _ := fake(t, map[string]reply{
		"GET /api/v1/asks/1": {200, `{"id":1,"state":"approved","title_id":2,"download":{"phase":"downloading","downloads":1,"size":100,"size_left":40,"eta":60}}`},
		"GET /api/v1/asks/2": {200, `{"id":2,"state":"available"}`},
		"GET /api/v1/asks/3": {404, `{"error":"no such ask"}`},
		"GET /api/v1/asks/4": {500, `{"error":"x"}`},
	})
	var refs []*pluginv1.TargetRef
	for _, id := range []string{"ask:1", "ask:2", "ask:3", "ask:4", "title:9"} {
		refs = append(refs, &pluginv1.TargetRef{Quality: id, ConnectionId: "1", ExternalId: id})
	}
	resp, err := (&router{}).CheckStatus(context.Background(), &pluginv1.CheckStatusRequest{Targets: refs, Connections: []*pluginv1.RouterConnection{conn}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*pluginv1.TargetStatus{}
	for _, s := range resp.GetStatuses() {
		got[s.GetQuality()] = s
	}
	if len(got) != 3 {
		t.Fatalf("statuses = %v", resp.GetStatuses())
	}
	if p := got["ask:1"].GetProgress(); got["ask:1"].GetStatus() != statusDownloading || p.GetBytesLeft() != 40 || p.GetBytesTotal() != 100 {
		t.Fatalf("ask:1 = %v", got["ask:1"])
	}
	if got["ask:2"].GetStatus() != statusCompleted || got["ask:3"].GetStatus() != statusFailed {
		t.Fatalf("ask:2 = %v, ask:3 = %v", got["ask:2"], got["ask:3"])
	}
}

func TestTestConnection(t *testing.T) {
	conn, _ := fake(t, map[string]reply{"GET /api/v1/asks": {200, `{"asks":[]}`}})
	test := func(c *pluginv1.RouterConnection) bool {
		resp, err := (&router{}).TestConnection(context.Background(), &pluginv1.TestConnectionRequest{Connection: c})
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetOk()
	}
	if !test(conn) {
		t.Fatal("good connection refused")
	}
	if test(&pluginv1.RouterConnection{BaseUrl: conn.GetBaseUrl(), ApiKey: "wrong"}) {
		t.Fatal("wrong key accepted")
	}
}

func TestManifestLoads(t *testing.T) {
	if _, err := loadManifest(); err != nil {
		t.Fatal(err)
	}
}
