package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

func init() {
	m.Register(uploadLimits, nil, "1798156800_upload_limits.go")
}

// Existing installations keep their original field settings until migrated.
func uploadLimits(app core.App) error {
	for _, item := range [][2]string{{"messages", "attachment"}, {"once_media", "file"}, {"users", "avatar"}} {
		c, err := app.FindCollectionByNameOrId(item[0])
		if err != nil {
			return err
		}
		f, ok := c.Fields.GetByName(item[1]).(*core.FileField)
		if !ok {
			return fmt.Errorf("missing file field %s.%s", item[0], item[1])
		}
		if f.MaxSize != attachmentMax {
			f.MaxSize = attachmentMax
			if err := app.Save(c); err != nil {
				return err
			}
		}
	}
	return nil
}

// PocketBase's five-minute default can interrupt a full-size upload below
// 14 Mbit/s. Allow longer transfers only after verifying the session.
func allowMediaTransfer(e *core.RequestEvent) {
	path := e.Request.URL.Path
	message := e.Request.Method == http.MethodPost && (path == "/api/app/messages" || path == "/api/app/messages/view-once")
	profile := e.Request.Method == http.MethodPatch && path == "/api/collections/users/records/"+e.Auth.Id
	upload := (message || profile) && strings.HasPrefix(e.Request.Header.Get("Content-Type"), "multipart/form-data")
	open := e.Request.Method == http.MethodPost && strings.HasPrefix(path, "/api/app/messages/") && strings.HasSuffix(path, "/open")
	if upload || open {
		controller := http.NewResponseController(e.Response)
		deadline := time.Now().Add(45 * time.Minute)
		if upload {
			_ = controller.SetReadDeadline(deadline)
		}
		_ = controller.SetWriteDeadline(deadline)
	}
}
