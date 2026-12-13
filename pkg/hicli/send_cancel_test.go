//go:build cgo

// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, you can obtain one at http://mozilla.org/MPL/2.0/.

package hicli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
)

const sendTestRoom id.RoomID = "!room:example.org"

type sendTestServer struct {
	client   *HiClient
	complete chan *jsoncmd.SendComplete
	started  chan string
	release  chan struct{}
	sends    atomic.Int32
}

// newSendTestServer returns a client whose message sends block until release
// is closed or the request is canceled.
func newSendTestServer(t *testing.T) *sendTestServer {
	t.Helper()
	ts := &sendTestServer{
		complete: make(chan *jsoncmd.SendComplete, 4),
		started:  make(chan string, 4),
		release:  make(chan struct{}),
	}
	db, err := dbutil.NewWithDialect(filepath.Join(t.TempDir(), "hicli.db")+"?_foreign_keys=on", "sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ts.client = New(db, nil, zerolog.Nop(), make([]byte, 32), func(evt any) {
		if sc, ok := evt.(*jsoncmd.SendComplete); ok {
			ts.complete <- sc
		}
	})
	if err := ts.client.DB.Upgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := ts.client.DB.Room.CreateRow(t.Context(), sendTestRoom); err != nil {
		t.Fatal(err)
	}
	ts.client.Account = &database.Account{UserID: "@test:example.org"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(req.URL.Path, "/send/") {
			_, _ = w.Write([]byte("{}"))
			return
		}
		ts.sends.Add(1)
		ts.started <- req.URL.Path[strings.LastIndexByte(req.URL.Path, '/')+1:]
		select {
		case <-ts.release:
			_, _ = w.Write([]byte(`{"event_id":"$sent"}`))
		case <-req.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		select {
		case <-ts.release:
		default:
			close(ts.release)
		}
	})
	ts.client.Client, err = mautrix.NewClient(server.URL, "@test:example.org", "token")
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func (ts *sendTestServer) send(t *testing.T) *database.Event {
	t.Helper()
	evt, err := ts.client.Send(t.Context(), sendTestRoom, event.EventMessage, &event.MessageEventContent{MsgType: event.MsgText, Body: "hi"}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return evt
}

func (ts *sendTestServer) waitStarted(t *testing.T, txnID string) {
	t.Helper()
	select {
	case got := <-ts.started:
		if got != txnID {
			t.Fatalf("started send %s, want %s", got, txnID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("send request did not start")
	}
}

func (ts *sendTestServer) waitComplete(t *testing.T, txnID string) *jsoncmd.SendComplete {
	t.Helper()
	select {
	case sc := <-ts.complete:
		if sc.Event.TransactionID != txnID {
			t.Fatalf("SendComplete for %s, want %s", sc.Event.TransactionID, txnID)
		}
		return sc
	case <-time.After(5 * time.Second):
		t.Fatalf("no SendComplete for %s", txnID)
		return nil
	}
}

func (ts *sendTestServer) stored(t *testing.T, txnID string) *database.Event {
	t.Helper()
	evt, err := ts.client.DB.Event.GetByTransactionID(context.Background(), txnID)
	if err != nil {
		t.Fatal(err)
	}
	return evt
}

func TestAsyncSendPreservesLocalEcho(t *testing.T) {
	ts := newSendTestServer(t)
	echo := ts.send(t)
	ts.waitStarted(t, echo.TransactionID)
	localID := echo.ID
	close(ts.release)
	if sc := ts.waitComplete(t, echo.TransactionID); sc.Error != nil || sc.Event.ID != "$sent" {
		t.Fatalf("send = %s, %v; want $sent", sc.Event.ID, sc.Error)
	}
	if echo.ID != localID {
		t.Fatalf("local echo changed from %s to %s", localID, echo.ID)
	}
}

func TestCancelQueuedSend(t *testing.T) {
	ts := newSendTestServer(t)
	first := ts.send(t)
	ts.waitStarted(t, first.TransactionID)
	queued := ts.send(t)

	if err := ts.client.CancelSend(t.Context(), queued.TransactionID); err != nil {
		t.Fatal(err)
	}
	if sc := ts.waitComplete(t, queued.TransactionID); !errors.Is(sc.Error, ErrSendCanceled) {
		t.Fatalf("queued send error = %v, want ErrSendCanceled", sc.Error)
	}
	if ts.stored(t, queued.TransactionID) != nil {
		t.Fatal("canceled queued send is still stored")
	}

	close(ts.release)
	if sc := ts.waitComplete(t, first.TransactionID); sc.Error != nil || sc.Event.ID != "$sent" {
		t.Fatalf("first send = %s, %v; want $sent", sc.Event.ID, sc.Error)
	}
	if n := ts.sends.Load(); n != 1 {
		t.Fatalf("send requests = %d, want 1", n)
	}
}

func TestCancelStartedSendFailsThenDeletes(t *testing.T) {
	ts := newSendTestServer(t)
	evt := ts.send(t)
	ts.waitStarted(t, evt.TransactionID)

	if err := ts.client.CancelSend(t.Context(), evt.TransactionID); err != nil {
		t.Fatal(err)
	}
	if sc := ts.waitComplete(t, evt.TransactionID); sc.Error == nil || errors.Is(sc.Error, ErrSendCanceled) {
		t.Fatalf("started send error = %v, want a send failure", sc.Error)
	}
	if stored := ts.stored(t, evt.TransactionID); stored == nil || stored.SendError != SendErrorAborted {
		t.Fatalf("started send stored as %+v, want an aborted local echo", stored)
	}

	if err := ts.client.CancelSend(t.Context(), evt.TransactionID); err != nil {
		t.Fatal(err)
	}
	if sc := ts.waitComplete(t, evt.TransactionID); !errors.Is(sc.Error, ErrSendCanceled) {
		t.Fatalf("failed send error = %v, want ErrSendCanceled", sc.Error)
	}
	if ts.stored(t, evt.TransactionID) != nil {
		t.Fatal("canceled failed send is still stored")
	}
}
