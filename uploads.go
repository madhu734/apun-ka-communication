package main

import (
	"fmt"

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
