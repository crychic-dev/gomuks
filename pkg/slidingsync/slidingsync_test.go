package slidingsync

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"maunium.net/go/mautrix"
)

func TestRoomResultDecode(t *testing.T) {
	var room RoomResult
	err := json.Unmarshal([]byte(`{
		"avatar": null,
		"initial": true,
		"required_state": [
			{"sender": "@a:x", "type": "m.room.create", "state_key": "", "content": {}},
			{"type": "m.room.topic", "state_key": ""}
		]
	}`), &room)
	if err != nil {
		t.Fatal(err)
	}
	if room.Name.Set {
		t.Error("omitted name decoded as set")
	}
	if !room.Avatar.Set || room.Avatar.Value != nil {
		t.Error("null avatar not decoded as explicit removal")
	}
	if IsStateStub(room.RequiredState[0]) || !IsStateStub(room.RequiredState[1]) {
		t.Error("state stub detection wrong")
	}
}

func TestSyncUnknownPos(t *testing.T) {
	var gotPath, gotPos string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotPos = r.URL.Query().Get("pos")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errcode":"M_UNKNOWN_POS","error":"expired"}`))
	}))
	defer srv.Close()
	cli, err := mautrix.NewClient(srv.URL, "@a:x", "tok")
	if err != nil {
		t.Fatal(err)
	}
	conn := &Conn{Client: cli, unstable: true}
	_, err = conn.Sync(context.Background(), &Request{Pos: "p1", ConnID: "main"})
	if !IsUnknownPos(err) {
		t.Fatalf("expected M_UNKNOWN_POS, got %v", err)
	}
	if gotPath != "/_matrix/client/unstable/org.matrix.simplified_msc3575/sync" {
		t.Errorf("path = %s", gotPath)
	}
	if gotPos != "p1" || gotBody["pos"] != nil || gotBody["conn_id"] != "main" {
		t.Errorf("body = %v", gotBody)
	}
}

func TestConnFallsBackToUnstable(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/_matrix/client/v4/sync" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errcode":"M_UNRECOGNIZED","error":"Unrecognized request"}`))
			return
		}
		_, _ = w.Write([]byte(`{"pos":"p2"}`))
	}))
	defer srv.Close()
	cli, _ := mautrix.NewClient(srv.URL, "@a:x", "tok")
	conn := &Conn{Client: cli}
	for range 2 {
		resp, err := conn.Sync(context.Background(), &Request{})
		if err != nil || resp.Pos != "p2" {
			t.Fatalf("resp %v err %v", resp, err)
		}
	}
	want := []string{"/_matrix/client/v4/sync", "/_matrix/client/unstable/org.matrix.simplified_msc3575/sync", "/_matrix/client/unstable/org.matrix.simplified_msc3575/sync"}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %v", paths)
	}
}
