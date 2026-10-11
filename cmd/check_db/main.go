package main

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

func main() {
	db, err := sql.Open("sqlite", "file:bot_data.db?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&cache=shared&mode=rwc")
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	defer db.Close()

	// List all conversations
	rows, err := db.Query("SELECT chat_id, summary, last_active, last_message_timestamp, user_name FROM conversations ORDER BY last_active DESC LIMIT 15")
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("=== Recent conversations ===")
	for rows.Next() {
		var chatID, summary string
		var lastActive, lastMsg sql.NullTime
		var userName sql.NullString
		if err := rows.Scan(&chatID, &summary, &lastActive, &lastMsg, &userName); err != nil {
			fmt.Printf("  Error scanning conversation: %v\n", err)
			continue
		}
		un := "<nil>"
		if userName.Valid {
			un = userName.String
		}
		fmt.Printf("  ChatID: %s, UserName: %s, LastMsg: %v\n", chatID, un, lastMsg.Time)
	}
	rows.Close()

	// Check if there are any messages in the messages table for recent conversations
	fmt.Println("\n=== Recent messages ===")
	rows, err = db.Query("SELECT conversation_chat_id, role, content, timestamp FROM messages ORDER BY timestamp DESC LIMIT 10")
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for rows.Next() {
		var chatID, role, content string
		var ts sql.NullTime
		if err := rows.Scan(&chatID, &role, &content, &ts); err != nil {
			fmt.Printf("  Error scanning message: %v\n", err)
			continue
		}
		fmt.Printf("  Chat: %s, Role: %s, Content: %q, Time: %v\n", chatID, role, content, ts.Time)
	}
	rows.Close()
	// Check the whatsapp device JIDs
	fmt.Println("\n=== whatsmeow devices ===")
	rows, err = db.Query("SELECT jid, push_name FROM whatsapp_device LIMIT 5")
	if err != nil {
		fmt.Printf("Error querying whatsapp_device: %v\n", err)
	} else {
		for rows.Next() {
			var jid, name sql.NullString
			if err := rows.Scan(&jid, &name); err != nil {
				fmt.Printf("  Error scanning device: %v\n", err)
				continue
			}
			fmt.Printf("  JID: %s\n", jid.String)
		}
		rows.Close()
	}
}
