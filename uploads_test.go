package main

import (
	"testing"

	"github.com/pocketbase/pocketbase/core"
)

func TestUpgradeExistingFileFields(t *testing.T) {
	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	fields := map[string]string{"messages": "attachment", "once_media": "file", "users": "avatar"}
	for name, key := range fields {
		c, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		field := c.Fields.GetByName(key).(*core.FileField)
		field.MaxSize = 50 << 20
		if name == "users" {
			field.MaxSize = 3 << 20
		}
		if err := app.Save(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := uploadLimits(app); err != nil {
		t.Fatal(err)
	}
	for name, key := range fields {
		c, err := app.FindCollectionByNameOrId(name)
		if err != nil {
			t.Fatal(err)
		}
		field := c.Fields.GetByName(key).(*core.FileField)
		if field.MaxSize != 524288000 || !field.Protected || field.MaxSelect != 1 || len(field.MimeTypes) == 0 {
			t.Errorf("unexpected settings for %s.%s", name, key)
		}
	}
}
