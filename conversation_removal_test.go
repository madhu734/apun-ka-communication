package main

import (
	"errors"
	"testing"

	"github.com/pocketbase/pocketbase/core"
)

func TestConversationAndAccountRemoval(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	bindConversationCleanup(app)
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	makeRow := func(collection string, fields map[string]any) *core.Record {
		t.Helper()
		r, err := newRow(app, collection)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range fields {
			r.Set(k, v)
		}
		if err := app.Save(r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	account := func(email string) *core.Record {
		return makeRow("users", map[string]any{"email": email, "password": "test-password-123"})
	}
	a, b, c := account("one@example.invalid"), account("two@example.invalid"), account("three@example.invalid")
	chat := func(first, second string) *core.Record {
		t.Helper()
		r, err := ensureConversation(app, []string{first, second})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	target, other := chat(a.Id, b.Id), chat(b.Id, c.Id)
	msg := makeRow("messages", map[string]any{"conversation": target.Id, "sender": a.Id, "kind": "text", "text": "hello", "client_message_id": "first"})
	makeRow("message_reactions", map[string]any{"message": msg.Id, "conversation": target.Id, "user": b.Id, "emoji": "+"})
	call := makeRow("calls", map[string]any{"conversation": target.Id, "caller": a.Id, "receiver": b.Id, "kind": "audio", "status": "connected", "room": "test-room"})
	if err := removeConversation(app, target.Id, c.Id, "everyone"); !errors.Is(err, errMissing) {
		t.Fatalf("nonmember removal: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := removeConversation(app, target.Id, a.Id, "me"); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkMessageHide(app, msg.Id, a.Id); !errors.Is(err, errMissing) {
		t.Fatalf("own message visibility after removal: %v", err)
	}
	if err := checkMessageHide(app, msg.Id, b.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := visibleCall(app, call.Id, a.Id); !errors.Is(err, errMissing) {
		t.Fatalf("own call still visible: %v", err)
	}
	ended, err := visibleCall(app, call.Id, b.Id)
	if err != nil || ended.GetString("status") != "ended" {
		t.Fatalf("peer call ending: %v", err)
	}
	if err := removeConversation(app, target.Id, b.Id, "everyone"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"messages", "message_reactions", "message_hides", "calls"} {
		rows, err := app.FindAllRecords(name)
		if err != nil || len(rows) != 0 {
			t.Fatalf("remaining %s: %d, %v", name, len(rows), err)
		}
	}
	if _, err := app.FindFirstRecordByData("room_cleanup", "room", "test-room"); err != nil {
		t.Fatal(err)
	}
	_ = chat(a.Id, b.Id)
	if err := app.Delete(a); err != nil {
		t.Fatal(err)
	}
	chats, err := app.FindAllRecords("conversations")
	if err != nil || len(chats) != 1 || chats[0].Id != other.Id {
		t.Fatalf("remaining chats: %v, %v", chats, err)
	}
}

func TestBootstrapDoesNotRestoreRemovedAccounts(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	bindConversationCleanup(app)
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOOTSTRAP_ADMIN_EMAIL", "")
	t.Setenv("BOOTSTRAP_USER1_EMAIL", "first@example.invalid")
	t.Setenv("BOOTSTRAP_USER2_EMAIL", "second@example.invalid")
	t.Setenv("BOOTSTRAP_USER1_PASSWORD", "test-password-first")
	t.Setenv("BOOTSTRAP_USER2_PASSWORD", "test-password-second")
	s := service{app: app}
	if err := s.bootstrap(); err != nil {
		t.Fatal(err)
	}
	first, err := app.FindAuthRecordByEmail("users", "first@example.invalid")
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(first); err != nil {
		t.Fatal(err)
	}
	if err := s.bootstrap(); err != nil {
		t.Fatal(err)
	}
	users, err := app.FindAllRecords("users")
	if err != nil || len(users) != 1 {
		t.Fatalf("remaining accounts: %d, %v", len(users), err)
	}
	chats, err := app.FindAllRecords("conversations")
	if err != nil || len(chats) != 0 {
		t.Fatalf("remaining chats: %d, %v", len(chats), err)
	}
}
