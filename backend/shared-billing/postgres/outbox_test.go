package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
)

func newMockDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectClose()
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close mock database: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("mock expectations: %v", err)
		}
	})
	return db, mock
}

func TestNewStoreRequiresDatabase(t *testing.T) {
	if _, err := NewStore(nil); err == nil {
		t.Fatal("expected nil database to be rejected")
	}
}

func TestTruncateReasonLimitsStoredText(t *testing.T) {
	reason := strings.Repeat("é", 600)
	got := truncateReason(reason)
	if len([]rune(got)) != 512 {
		t.Fatalf("rune length = %d, want 512", len([]rune(got)))
	}
}

func TestInsertTxWritesImmutableEvent(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Errorf("close mock database: %v", err)
		}
	})

	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	event := validEvent()
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	fingerprint := hex.EncodeToString(sum[:])

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO shared_billing_usage_outbox")).
		WithArgs(event.EventID, sqlmock.AnyArg(), fingerprint).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(42))
	mock.ExpectCommit()

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertTx(context.Background(), tx, event); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestInsertTxAcceptsExactReplayAndRejectsConflictingPayload(t *testing.T) {
	for _, tc := range []struct {
		name          string
		existingHash  string
		wantConflict  bool
	}{
		{name: "same payload", existingHash: eventFingerprint(t, validEvent())},
		{name: "different payload", existingHash: strings.Repeat("0", 64), wantConflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				mock.ExpectClose()
				if err := db.Close(); err != nil {
					t.Errorf("close mock database: %v", err)
				}
			})
			store, err := NewStore(db)
			if err != nil {
				t.Fatal(err)
			}
			event := validEvent()
			mock.ExpectBegin()
			mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO shared_billing_usage_outbox")).
				WithArgs(event.EventID, sqlmock.AnyArg(), eventFingerprint(t, event)).
				WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectQuery(regexp.QuoteMeta("SELECT payload_fingerprint")).
				WithArgs(event.EventID).
				WillReturnRows(sqlmock.NewRows([]string{"payload_fingerprint"}).AddRow(tc.existingHash))
			if tc.wantConflict {
				mock.ExpectRollback()
			} else {
				mock.ExpectCommit()
			}

			tx, err := db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			err = store.InsertTx(context.Background(), tx, event)
			if tc.wantConflict {
				if !errors.Is(err, ErrPayloadConflict) {
					t.Fatalf("InsertTx error = %v, want ErrPayloadConflict", err)
				}
				if err := tx.Rollback(); err != nil {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatalf("InsertTx exact replay: %v", err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClaimReturnsEventAndAttemptFence(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Errorf("close mock database: %v", err)
		}
	})
	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	event := validEvent()
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery(regexp.QuoteMeta("WITH candidates AS")).
		WithArgs(int64(10), time.Second.Microseconds()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "event_id", "payload", "attempts"}).
			AddRow(int64(42), event.EventID, payload, 3))

	items, err := store.Claim(context.Background(), 10, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "42" || items[0].Attempts != 3 || items[0].Event.EventID != event.EventID {
		t.Fatalf("unexpected claimed item: %+v", items)
	}
}

func TestLeaseUpdatesRejectStaleAttempt(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Errorf("close mock database: %v", err)
		}
	})
	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	item := sharedbilling.OutboxItem{ID: "42", Attempts: 2}

	mock.ExpectExec(regexp.QuoteMeta("UPDATE shared_billing_usage_outbox")).
		WithArgs(int64(42), int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	if err := store.MarkDelivered(context.Background(), item); !errors.Is(err, sharedbilling.ErrOutboxLeaseLost) {
		t.Fatalf("MarkDelivered error = %v, want ErrOutboxLeaseLost", err)
	}

}

func TestRetryAndHoldUpdatesUseClaimAttempt(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		mock.ExpectClose()
		if err := db.Close(); err != nil {
			t.Errorf("close mock database: %v", err)
		}
	})
	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	item := sharedbilling.OutboxItem{ID: "42", Attempts: 4}
	reason := "temporary provider failure"
	delay := 3 * time.Second

	mock.ExpectExec(regexp.QuoteMeta("UPDATE shared_billing_usage_outbox")).
		WithArgs(int64(42), int64(4), delay.Microseconds(), reason).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := store.ScheduleRetry(context.Background(), item, delay, reason); err != nil {
		t.Fatal(err)
	}

	mock.ExpectExec(regexp.QuoteMeta("UPDATE shared_billing_usage_outbox")).
		WithArgs(int64(42), int64(4), reason).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := store.MarkHeld(context.Background(), item, reason); err != nil {
		t.Fatal(err)
	}
}

func validEvent() sharedbilling.UsageEvent {
	return sharedbilling.UsageEvent{
		EventID:            "evt-stable",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		Source:             "api",
		Properties:         map[string]any{"input_tokens": 10, "output_tokens": 5},
	}
}

func eventFingerprint(t *testing.T, event sharedbilling.UsageEvent) string {
	t.Helper()
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

