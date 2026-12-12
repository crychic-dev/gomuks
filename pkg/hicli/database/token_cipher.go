// Copyright (c) 2026 Tulir Asokan
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package database

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

type tokenCipher struct{ aead cipher.AEAD }

func newTokenCipher(key []byte) (*tokenCipher, error) {
	if len(key) != 32 {
		return nil, errors.New("token encryption requires a 32-byte key")
	}
	derived, err := hkdf.Key(sha256.New, key, nil, "gomuks/account-tokens/v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &tokenCipher{aead: aead}, nil
}

func tokenContext(account *Account, field string) []byte {
	raw, _ := json.Marshal([]string{"v1", account.HomeserverURL, account.UserID.String(), account.DeviceID.String(), field})
	return raw
}

func (c *tokenCipher) seal(account *Account, field, token string) string {
	encrypted := c.aead.Seal(nil, nil, []byte(token), tokenContext(account, field))
	return base64.StdEncoding.EncodeToString(encrypted)
}

func (c *tokenCipher) open(account *Account, field, value string) (string, error) {
	encrypted, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", fmt.Errorf("decode encrypted %s: %w", field, err)
	}
	plain, err := c.aead.Open(nil, nil, encrypted, tokenContext(account, field))
	if err != nil {
		return "", fmt.Errorf("authenticate encrypted %s: %w", field, err)
	}
	return string(plain), nil
}
