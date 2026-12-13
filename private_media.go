package main

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
	"github.com/pocketbase/pocketbase/tools/filesystem"
)

func init() {
	m.Register(privateMediaSchema, nil, "1797200000_private_media.go")
}

func privateMediaSchema(app core.App) error {
	messages, err := app.FindCollectionByNameOrId("messages")
	if err != nil {
		return err
	}
	messages.Fields.Add(&core.BoolField{Name: "view_once"}, date("opened_at"))
	if err := app.Save(messages); err != nil {
		return err
	}
	// This collection has no client rules. Even a normal protected-file token
	// must never provide access to the original, a thumbnail or a range request.
	link := relation("message", messages, true)
	link.CascadeDelete = true
	media := collection("once_media", link, &core.FileField{
		Name: "file", Required: true, Protected: true, MaxSelect: 1, MaxSize: attachmentMax,
		MimeTypes: []string{"image/png", "image/jpeg", "image/webp", "video/mp4", "video/webm"},
	})
	media.AddIndex("idx_once_media_message", true, "message", "")
	return app.Save(media)
}

func saveOnceMedia(tx core.App, message string, file *filesystem.File) error {
	record, err := newRow(tx, "once_media")
	if err != nil {
		return err
	}
	record.Set("message", message)
	record.Set("file", file)
	return tx.Save(record)
}

func retireHiddenMedia(tx core.App, message, user string) error {
	msg, err := tx.FindRecordById("messages", message)
	if err != nil {
		return err
	}
	if !msg.GetBool("view_once") || msg.GetString("sender") == user || !msg.GetDateTime("opened_at").IsZero() {
		return nil
	}
	if err := deleteRelated(tx, "once_media", "message = {:id}", dbx.Params{"id": message}); err != nil {
		return err
	}
	msg.Set("attachment_bytes", 0)
	msg.Set("deleted_at", time.Now())
	return tx.Save(msg)
}

func validateVisual(file *filesystem.File, kind string) error {
	r, err := file.Reader.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	buf := make([]byte, 512)
	n, err := io.ReadFull(r, buf)
	if n == 0 || (err != nil && !errors.Is(err, io.ErrUnexpectedEOF)) {
		return errInvalid
	}
	mime := http.DetectContentType(buf[:n])
	if !strings.HasPrefix(mime, kind+"/") {
		return errInvalid
	}
	return nil
}

func (s *service) openOnce(e *core.RequestEvent) error {
	fs, err := s.app.NewFilesystem()
	if err != nil {
		return apiError(e, err)
	}
	defer fs.Close()
	var payload *core.Record
	var size int64
	var stream io.ReadCloser
	var contentType string
	err = s.app.RunInTransaction(func(tx core.App) error {
		msg, err := messageInConversation(tx, e.Request.PathValue("id"), e.Auth.Id)
		if err != nil {
			return err
		}
		if !msg.GetBool("view_once") || msg.GetString("sender") == e.Auth.Id || !msg.GetDateTime("deleted_at").IsZero() {
			return errMissing
		}
		if !msg.GetDateTime("opened_at").IsZero() {
			return errConflict
		}
		payload, err = tx.FindFirstRecordByData("once_media", "message", msg.Id)
		if errors.Is(err, sql.ErrNoRows) {
			return errMissing
		}
		if err != nil {
			return err
		}
		reader, err := fs.GetReader(payload.BaseFilesPath() + "/" + payload.GetString("file"))
		if err != nil {
			return err
		}
		stream = reader
		size = reader.Size()
		contentType = reader.ContentType()
		msg.Set("opened_at", time.Now())
		msg.Set("attachment_bytes", 0)
		return tx.Save(msg)
	})
	if err != nil {
		if stream != nil {
			_ = stream.Close()
		}
		return apiError(e, err)
	}
	// Commit the claim before sending a byte. A concurrent device can never
	// claim the same item. A failed or interrupted transfer still consumes it.
	defer func() {
		_ = stream.Close()
		if err := s.app.Delete(payload); err != nil {
			s.app.Logger().Warn("One-time media cleanup pending", "error", err)
		}
	}()
	header := e.Response.Header()
	header.Set("Cache-Control", "private, no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Length", strconv.FormatInt(size, 10))
	return e.Stream(http.StatusOK, contentType, stream)
}

// Recover cleanup if the process stopped after committing a claim.
func (s *service) cleanOpenedMedia() {
	err := deleteRelated(s.app, "once_media", "message.opened_at != '' && message.opened_at < {:cutoff}", dbx.Params{"cutoff": time.Now().UTC().Add(-10 * time.Minute).Format("2006-01-02 15:04:05.000Z")})
	if err != nil {
		s.app.Logger().Error("One-time media cleanup failed", "error", err)
	}
}
