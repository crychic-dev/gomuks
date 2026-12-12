//go:build cgo

// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, you can obtain one at http://mozilla.org/MPL/2.0/.

package hicli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/backup"
	"maunium.net/go/mautrix/crypto/olm"
	"maunium.net/go/mautrix/id"
)

func TestKeyBackupUploadControl(t *testing.T) {
	const roomID id.RoomID = "!room:example.org"
	const backupPath = "/_matrix/client/v3/room_keys/keys"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db, err := dbutil.NewWithDialect(filepath.Join(t.TempDir(), "hicli.db"), "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := New(db, nil, zerolog.Nop(), make([]byte, 32), func(any) {})
	if err := client.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.CryptoStore.DB.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	client.KeyBackupVersion = "1"
	client.KeyBackupKey, err = backup.NewMegolmBackupKey()
	if err != nil {
		t.Fatal(err)
	}

	account := crypto.NewOlmAccount()
	newSession := func() *crypto.InboundGroupSession {
		t.Helper()
		outbound, err := olm.NewOutboundGroupSession()
		if err != nil {
			t.Fatal(err)
		}
		session, err := crypto.NewInboundGroupSession(account.IdentityKey(), account.SigningKey(), roomID, outbound.Key(), time.Hour, 100, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	pending := newSession()
	if err := client.Crypto.StoreGroupSession(ctx, pending); err != nil {
		t.Fatal(err)
	}

	previous := newSession()
	exported, err := previous.Internal.Export(previous.Internal.FirstKnownIndex())
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := backup.EncryptSessionData(client.KeyBackupKey, &backup.MegolmSessionData{
		Algorithm:         id.AlgorithmMegolmV1,
		SenderClaimedKeys: backup.SenderClaimedKeys{Ed25519: previous.SigningKey},
		SenderKey:         previous.SenderKey,
		SessionKey:        string(exported),
	})
	if err != nil {
		t.Fatal(err)
	}
	var uploadMutex sync.Mutex
	var uploads []mautrix.ReqKeyBackup
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("version") != "1" {
			t.Errorf("unexpected backup version in %s", req.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodGet && req.URL.Path == backupPath+"/"+roomID.String()+"/"+previous.ID().String():
			_ = json.NewEncoder(w).Encode(map[string]any{"session_data": encrypted})
		case req.Method == http.MethodPut && req.URL.Path == backupPath:
			var body mautrix.ReqKeyBackup
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Errorf("decode upload: %v", err)
				http.Error(w, "invalid upload", http.StatusBadRequest)
				return
			}
			uploadMutex.Lock()
			uploads = append(uploads, body)
			uploadMutex.Unlock()
			_ = json.NewEncoder(w).Encode(mautrix.RespRoomKeysUpdate{})
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL)
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(server.Close)
	client.Client, err = mautrix.NewClient(server.URL, "@test:example.org", "token")
	if err != nil {
		t.Fatal(err)
	}

	client.SetKeyBackupUploadEnabled(false)
	client.uploadKeysToBackup(ctx)
	uploadMutex.Lock()
	disabledUploads := len(uploads)
	uploadMutex.Unlock()
	if disabledUploads != 0 {
		t.Fatalf("uploads while disabled = %d, want 0", disabledUploads)
	}
	restored, err := client.fetchFromKeyBackup(ctx, roomID, previous.ID())
	if err != nil || restored == nil {
		t.Fatalf("restore while uploads disabled: %v", err)
	}

	client.SetKeyBackupUploadEnabled(true)
	select {
	case <-client.requestQueueWakeup:
	default:
		t.Fatal("enabling uploads did not wake the request queue")
	}
	client.uploadKeysToBackup(ctx)
	uploadMutex.Lock()
	defer uploadMutex.Unlock()
	if len(uploads) != 1 {
		t.Fatalf("uploads after enabling = %d, want 1", len(uploads))
	}
	if _, found := uploads[0].Rooms[roomID].Sessions[pending.ID()]; !found {
		t.Fatal("first upload after enabling omitted the pending session")
	}
}
