package main

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/livekit/protocol/livekit"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
	"github.com/pocketbase/pocketbase/tools/hook"
)

func init() { m.Register(conversationRemovalSchema, nil, "1796950000_conversation_removal.go") }

func conversationRemovalSchema(app core.App) error {
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	for _, name := range []string{"conversations", "calls", "conversation_members", "messages", "message_reactions", "devices", "notification_outbox", "account_codes"} {
		c, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			return err
		}
		var cascade []string
		switch name {
		case "conversations":
			c.Fields.Add(&core.RelationField{Name: "hidden_for", CollectionId: users.Id, MaxSelect: 1, Hidden: true})
		case "calls":
			cascade = []string{"conversation"}
			c.Fields.Add(&core.RelationField{Name: "hidden_for", CollectionId: users.Id, MaxSelect: 2, Hidden: true})
			c.ListRule = ptr("(" + *c.ListRule + ") && hidden_for.id != @request.auth.id")
			c.ViewRule = c.ListRule
		case "conversation_members", "messages":
			cascade = []string{"conversation"}
		case "message_reactions":
			cascade = []string{"conversation", "message"}
		case "devices", "account_codes":
			cascade = []string{"user"}
		case "notification_outbox":
			cascade = []string{"user", "device"}
		}
		for _, field := range cascade {
			c.Fields.GetByName(field).(*core.RelationField).CascadeDelete = true
		}
		if err := app.Save(c); err != nil {
			return err
		}
	}
	// A LiveKit retry needs only the room name, even after its call row has gone.
	jobs := collection("room_cleanup", &core.TextField{Name: "room", Required: true, Max: 80})
	jobs.AddIndex("idx_room_cleanup", true, "room", "")
	if err := app.Save(jobs); err != nil {
		return err
	}
	// Older installations may already have invited users before this migration.
	if _, err := app.DB().NewQuery("CREATE TABLE _app_initial_setup (id INTEGER PRIMARY KEY CHECK (id=1))").Execute(); err != nil {
		return err
	}
	_, err = app.DB().NewQuery("INSERT INTO _app_initial_setup SELECT 1 WHERE EXISTS (SELECT 1 FROM users)").Execute()
	return err
}

func deleteRelated(app core.App, name, filter string, params dbx.Params) error {
	rows, err := app.FindRecordsByFilter(name, filter, "", 0, 0, params)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := app.Delete(row); err != nil {
			return err
		}
	}
	return nil
}

func bindConversationCleanup(app core.App) {
	// PocketBase opens the record-delete transaction at priority 99.
	app.OnRecordDeleteExecute("users", "conversations", "calls").Bind(&hook.Handler[*core.RecordEvent]{
		Priority: 100,
		Func: func(e *core.RecordEvent) error {
			id := dbx.Params{"id": e.Record.Id}
			switch e.Record.Collection().Name {
			case "users":
				if err := deleteRelated(e.App, "conversations", "members.id ?= {:id}", id); err != nil {
					return err
				}
			case "conversations":
				if err := deleteRelated(e.App, "notification_outbox", "event = 'new_message' && reference = {:id}", id); err != nil {
					return err
				}
				members := e.Record.GetStringSlice("members")
				if len(members) == 2 {
					if err := deleteRelated(e.App, "message_requests", "pair = {:pair}", dbx.Params{"pair": pairKey(members)}); err != nil {
						return err
					}
				}
			case "calls":
				if err := deleteRelated(e.App, "notification_outbox", "(event = 'incoming_call' || event = 'call_ended') && reference = {:id}", id); err != nil {
					return err
				}
				status := e.Record.GetString("status")
				if status == "ringing" || status == "accepted" || status == "connected" || e.Record.GetBool("cleanup_pending") {
					job, err := newRow(e.App, "room_cleanup")
					if err != nil {
						return err
					}
					job.Set("room", e.Record.GetString("room"))
					if err := e.App.Save(job); err != nil {
						return err
					}
				}
			}
			return e.Next()
		},
	})
}

func (s *service) cleanRemovedRooms() {
	jobs, err := s.app.FindRecordsByFilter("room_cleanup", "", "created", 25, 0)
	if err != nil {
		s.app.Logger().Error("Room cleanup queue unavailable", "error", err)
		return
	}
	for _, job := range jobs {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		_, err := s.room.DeleteRoom(ctx, &livekit.DeleteRoomRequest{Room: job.GetString("room")})
		cancel()
		if err == nil || roomMissing(err) {
			_ = s.app.Delete(job)
		}
	}
}

func revealConversation(app core.App, chat *core.Record) error {
	if chat.GetString("hidden_for") == "" {
		return nil
	}
	chat.Set("hidden_for", "")
	return app.Save(chat)
}

func (s *service) deleteConversation(e *core.RequestEvent) error {
	err := removeConversation(s.app, e.Request.PathValue("id"), e.Auth.Id, e.Request.URL.Query().Get("scope"))
	if err != nil {
		return apiError(e, err)
	}
	return e.NoContent(204)
}

func removeConversation(app core.App, id, user, scope string) error {
	if scope != "me" && scope != "everyone" {
		return errInvalid
	}
	return app.RunInTransaction(func(tx core.App) error {
		chat, err := tx.FindRecordById("conversations", id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !slices.Contains(chat.GetStringSlice("members"), user) {
			return errMissing
		}
		hidden := chat.GetString("hidden_for")
		if scope == "everyone" || (hidden != "" && hidden != user) {
			return tx.Delete(chat)
		}
		if hidden == user {
			return nil
		}
		// Persist individual hides so reopening the chat never reveals its old history.
		params := dbx.Params{"chat": chat.Id, "user": user}
		private, err := tx.FindRecordsByFilter("messages", "conversation = {:chat} && view_once = true && opened_at = '' && deleted_at = '' && sender != {:user}", "", 0, 0, params)
		if err != nil {
			return err
		}
		for _, msg := range private {
			if err := retireHiddenMedia(tx, msg.Id, user); err != nil {
				return err
			}
		}
		var ids []string
		err = tx.DB().NewQuery("SELECT id FROM messages WHERE conversation={:chat} AND NOT EXISTS (SELECT 1 FROM message_hides h WHERE h.message=messages.id AND h.user={:user})").Bind(params).Column(&ids)
		if err != nil {
			return err
		}
		for _, id := range ids {
			hide, err := newRow(tx, "message_hides")
			if err != nil {
				return err
			}
			hide.Set("user", user)
			hide.Set("conversation", chat.Id)
			hide.Set("message", id)
			if err := tx.Save(hide); err != nil {
				return err
			}
		}
		calls, err := tx.FindRecordsByFilter("calls", "conversation = {:chat}", "", 0, 0, params)
		if err != nil {
			return err
		}
		for _, call := range calls {
			status := call.GetString("status")
			if status == "ringing" || status == "accepted" || status == "connected" {
				peer := call.GetString("caller")
				if peer == user {
					peer = call.GetString("receiver")
				}
				endStatus := "ended"
				if status == "ringing" {
					if call.GetString("caller") == user {
						endStatus = "cancelled"
					} else {
						endStatus = "rejected"
					}
				}
				finish(call, endStatus)
				if err := enqueue(tx, peer, "call_ended", call.Id, time.Now().Add(2*time.Minute)); err != nil {
					return err
				}
			}
			hidden := call.GetStringSlice("hidden_for")
			if !slices.Contains(hidden, user) {
				call.Set("hidden_for", append(hidden, user))
				if err := tx.Save(call); err != nil {
					return err
				}
			}
			if err := deleteRelated(tx, "notification_outbox", "user = {:user} && reference = {:call} && (event = 'incoming_call' || event = 'call_ended')", dbx.Params{"user": user, "call": call.Id}); err != nil {
				return err
			}
		}
		if err := deleteRelated(tx, "notification_outbox", "event = 'new_message' && reference = {:chat} && user = {:user}", params); err != nil {
			return err
		}
		chat.Set("hidden_for", user)
		return tx.Save(chat)
	})
}
