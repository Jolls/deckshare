package db

import (
	"context"
	"testing"
)

// Several statements can only agree with each other under REPEATABLE READ: the default level gives
// each one its own snapshot.
func TestReadSnapshot_IsRepeatableReadOnThePool(t *testing.T) {
	ctx := context.Background()
	var isolation, readOnly string
	err := ReadSnapshot(ctx, testPool(t), func(tx DBTX) error {
		if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "SHOW transaction_read_only").Scan(&readOnly)
	})
	if err != nil {
		t.Fatalf("ReadSnapshot: %v", err)
	}
	if isolation != "repeatable read" || readOnly != "on" {
		t.Errorf("isolation %q, read only %q; want \"repeatable read\", \"on\"", isolation, readOnly)
	}
}
