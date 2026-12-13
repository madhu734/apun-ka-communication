package main

import (
	"bytes"
	"image"
	"image/png"
	"net/http/httptest"
	"testing"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/filesystem"
)

func TestOnceMediaCanOnlyBeClaimedByRecipientOnce(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	makeUser := func(email string) *core.Record {
		t.Helper()
		user, err := newRow(app, "users")
		if err != nil {
			t.Fatal(err)
		}
		user.SetEmail(email)
		user.SetPassword("test-password-123")
		if err := app.Save(user); err != nil {
			t.Fatal(err)
		}
		return user
	}
	sender := makeUser("sender@example.invalid")
	receiver := makeUser("receiver@example.invalid")
	chat, err := ensureConversation(app, []string{sender.Id, receiver.Id})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := newRow(app, "messages")
	if err != nil {
		t.Fatal(err)
	}
	msg.Set("conversation", chat.Id)
	msg.Set("sender", sender.Id)
	msg.Set("kind", "image")
	msg.Set("client_message_id", "private")
	msg.Set("view_once", true)
	if err := app.Save(msg); err != nil {
		t.Fatal(err)
	}
	var content bytes.Buffer
	if err := png.Encode(&content, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	file, err := filesystem.NewFileFromBytes(content.Bytes(), "test.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveOnceMedia(app, msg.Id, file); err != nil {
		t.Fatal(err)
	}
	s := service{app: app}
	open := func(user *core.Record) *httptest.ResponseRecorder {
		event := &core.RequestEvent{App: app, Auth: user}
		event.Request = httptest.NewRequest("POST", "/", nil)
		event.Request.SetPathValue("id", msg.Id)
		recorder := httptest.NewRecorder()
		event.Response = recorder
		err := s.openOnce(event)
		if user == sender && err == nil {
			t.Error("sender should not receive a one-time file")
		}
		if err != nil && user != sender {
			t.Errorf("open: %v", err)
		}
		return recorder
	}
	response := open(sender)
	if bytes.Equal(response.Body.Bytes(), content.Bytes()) {
		t.Fatal("sender claimed media")
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- open(receiver) }()
	}
	success := 0
	for range 2 {
		result := <-results
		switch result.Code {
		case 200:
			success++
			if !bytes.Equal(result.Body.Bytes(), content.Bytes()) || result.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatal("invalid one-time response")
			}
		case 409:
		default:
			t.Errorf("unexpected status %d", result.Code)
		}
	}
	if success != 1 {
		t.Fatalf("successful claims: %d", success)
	}
	if rows, err := app.FindAllRecords("once_media"); err != nil || len(rows) != 0 {
		t.Fatalf("private media not removed: %v", err)
	}
}
