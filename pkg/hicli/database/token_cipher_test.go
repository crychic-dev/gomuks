// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package database

import (
	"bytes"
	"testing"

	"maunium.net/go/mautrix/id"
)

func TestTokenCipherAuthentication(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	tokens, err := newTokenCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	account := &Account{UserID: "@alice:example.org", DeviceID: "A", HomeserverURL: "https://example.org"}
	encrypted := tokens.seal(account, "access_token", "test-access-token")
	got, err := tokens.open(account, "access_token", encrypted)
	if err != nil || got != "test-access-token" {
		t.Fatalf("round trip: %v", err)
	}
	if encrypted == tokens.seal(account, "access_token", "test-access-token") {
		t.Fatal("nonce reused")
	}
	otherKey, _ := newTokenCipher(bytes.Repeat([]byte{8}, 32))
	if _, err := otherKey.open(account, "access_token", encrypted); err == nil {
		t.Fatal("accepted another key")
	}
	for _, changed := range []Account{
		{UserID: id.UserID("@bob:example.org"), DeviceID: account.DeviceID, HomeserverURL: account.HomeserverURL},
		{UserID: account.UserID, DeviceID: "B", HomeserverURL: account.HomeserverURL},
		{UserID: account.UserID, DeviceID: account.DeviceID, HomeserverURL: "https://other.example.org"},
	} {
		if _, err := tokens.open(&changed, "access_token", encrypted); err == nil {
			t.Fatal("accepted changed account binding")
		}
	}
	if _, err := tokens.open(account, "refresh_token", encrypted); err == nil {
		t.Fatal("accepted another token field")
	}
	if _, err := tokens.open(account, "access_token", encrypted[:len(encrypted)-4]); err == nil {
		t.Fatal("accepted truncated ciphertext")
	}
	if _, err := tokens.open(account, "access_token", "invalid base64"); err == nil {
		t.Fatal("accepted malformed ciphertext")
	}
}
