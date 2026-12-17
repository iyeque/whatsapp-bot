package whatsapp

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// newQueueBot returns a Bot backed by a fresh temp SQLite with just the
// inbound_queue table, for queue-mechanics tests (no full bot init).
func newQueueBot(t *testing.T) *Bot {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS inbound_queue (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id TEXT NOT NULL UNIQUE,
		chat_jid TEXT NOT NULL,
		sender_jid TEXT NOT NULL,
		text TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		processed INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatal(err)
	}
	return &Bot{SqlDB: db}
}

func countQueue(t *testing.T, b *Bot, processed int) int {
	t.Helper()
	var n int
	if err := b.SqlDB.QueryRow(`SELECT COUNT(*) FROM inbound_queue WHERE processed = ?`, processed).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestInboundQueueDedupeAndMark proves enqueue dedupes by message id, mark marks
// processed, and unprocessed rows remain queryable for replay.
func TestInboundQueueDedupeAndMark(t *testing.T) {
	b := newQueueBot(t)

	// Enqueue twice with the same id -> one row (OR IGNORE dedupe).
	b.enqueueInbound("msg-1", "111@s.whatsapp.net", "111@s.whatsapp.net", "hello one")
	b.enqueueInbound("msg-1", "111@s.whatsapp.net", "111@s.whatsapp.net", "hello one")
	if n := countQueue(t, b, 0); n != 1 {
		t.Fatalf("expected 1 unprocessed row after dedupe, got %d", n)
	}

	b.enqueueInbound("msg-2", "111@s.whatsapp.net", "111@s.whatsapp.net", "hello two")
	if n := countQueue(t, b, 0); n != 2 {
		t.Fatalf("expected 2 unprocessed rows, got %d", n)
	}

	// Mark msg-1 processed.
	b.markInboundProcessed("msg-1")
	if n := countQueue(t, b, 0); n != 1 {
		t.Fatalf("expected 1 unprocessed after marking msg-1, got %d", n)
	}
	if n := countQueue(t, b, 1); n != 1 {
		t.Fatalf("expected 1 processed row, got %d", n)
	}

	// Empty message id must be a no-op (not inserted).
	b.enqueueInbound("", "111@s.whatsapp.net", "111@s.whatsapp.net", "no id")
	if n := countQueue(t, b, 0); n != 1 {
		t.Fatalf("expected still 1 unprocessed (empty id ignored), got %d", n)
	}

	// All processed -> replayInbound should be a clean no-op (no unprocessed rows).
	b.markInboundProcessed("msg-2")
	if n := countQueue(t, b, 0); n != 0 {
		t.Fatalf("expected 0 unprocessed, got %d", n)
	}
	// replayInbound on empty queue must not error/panic.
	b.replayInbound()
	if n := countQueue(t, b, 0); n != 0 {
		t.Fatalf("expected still 0 unprocessed after replay no-op, got %d", n)
	}
}