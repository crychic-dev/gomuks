// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"go.mau.fi/util/dbutil"
)

var accountTokenUpgrades = dbutil.BuildUpgradeTable().WithRaw(0, 1, 1,
	"Create encrypted account token storage", dbutil.TxnModeOn,
	func(ctx context.Context, db *dbutil.Database) error {
		_, err := db.Exec(ctx, `
			CREATE TABLE hicli_account_tokens (
				user_id TEXT PRIMARY KEY REFERENCES account(user_id) ON DELETE CASCADE,
				access_token TEXT NOT NULL,
				refresh_token TEXT NOT NULL
			)
		`)
		if err != nil {
			return err
		}
		_, err = db.Exec(ctx, "CREATE TABLE hicli_account_token_cleanup (pending INTEGER PRIMARY KEY CHECK (pending = 1))")
		return err
	}).Finish()

func (aq *AccountQuery) readEncryptedTokens(ctx context.Context, account *Account, tokens *tokenCipher) (bool, error) {
	var access, refresh string
	err := aq.GetDB().QueryRow(ctx, "SELECT access_token, refresh_token FROM hicli_account_tokens WHERE user_id=$1", account.UserID).Scan(&access, &refresh)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if tokens == nil {
		return true, errors.New("account tokens require an encryption key")
	}
	account.AccessToken, err = tokens.open(account, "access_token", access)
	if err != nil {
		return true, err
	}
	account.RefreshToken, err = tokens.open(account, "refresh_token", refresh)
	return true, err
}

func (aq *AccountQuery) writeEncryptedTokens(ctx context.Context, account *Account, tokens *tokenCipher) error {
	return aq.Exec(ctx, `
		INSERT INTO hicli_account_tokens (user_id, access_token, refresh_token) VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE SET access_token=excluded.access_token, refresh_token=excluded.refresh_token
	`,
		account.UserID, tokens.seal(account, "access_token", account.AccessToken), tokens.seal(account, "refresh_token", account.RefreshToken))
}

// EncryptTokens upgrades the independent token extension and migrates existing accounts.
// Call it after upgrading the client database and before loading or logging into an account.
func (aq *AccountQuery) EncryptTokens(ctx context.Context, key []byte) error {
	tokens, err := newTokenCipher(key)
	if err != nil {
		return err
	}
	db := aq.GetDB()
	extension := db.Child("hicli_account_token_version", accountTokenUpgrades, nil)
	if err := extension.Upgrade(ctx); err != nil {
		return fmt.Errorf("upgrade account token extension: %w", err)
	}
	if db.Dialect == dbutil.SQLite {
		if _, err := db.Exec(ctx, "PRAGMA secure_delete=ON"); err != nil {
			return err
		}
	}
	err = db.DoTxn(ctx, nil, func(ctx context.Context) error {
		accounts, err := aq.QueryMany(ctx, "SELECT user_id, device_id, access_token, homeserver_url, next_batch, client_id, refresh_token, expiry, displayname, avatar_url FROM account")
		if err != nil {
			return err
		}
		migrated := false
		for _, account := range accounts {
			found, err := aq.readEncryptedTokens(ctx, account, tokens)
			if err != nil {
				return err
			}
			if found {
				continue
			}
			if err := aq.writeEncryptedTokens(ctx, account, tokens); err != nil {
				return err
			}
			if err := aq.Exec(ctx, "UPDATE account SET access_token='', refresh_token='' WHERE user_id=$1", account.UserID); err != nil {
				return err
			}
			migrated = true
		}
		if migrated {
			return aq.Exec(ctx, "INSERT INTO hicli_account_token_cleanup (pending) VALUES (1) ON CONFLICT DO NOTHING")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("migrate account tokens: %w", err)
	}
	var pending bool
	if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM hicli_account_token_cleanup)").Scan(&pending); err != nil {
		return err
	}
	if pending && db.Dialect == dbutil.SQLite {
		if err := checkpointTokens(ctx, db); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, "VACUUM"); err != nil {
			return fmt.Errorf("compact migrated account tokens: %w", err)
		}
		if err := checkpointTokens(ctx, db); err != nil {
			return err
		}
	}
	if pending {
		if _, err := db.Exec(ctx, "DELETE FROM hicli_account_token_cleanup"); err != nil {
			return err
		}
	}
	aq.tokens = tokens
	return nil
}

func checkpointTokens(ctx context.Context, db *dbutil.Database) error {
	var busy, pages, checkpointed int
	if err := db.QueryRow(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &checkpointed); err != nil {
		return err
	}
	if busy != 0 {
		return errors.New("account token cleanup is waiting for another database reader")
	}
	return nil
}
