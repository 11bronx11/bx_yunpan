package main

import (
	"testing"

	"github.com/11bronx11/bx_yunpan/backend/internal/testdb"
)

func TestAlignControlLegacyResultCursor(t *testing.T) {
	for _, tc := range []struct {
		name, key, value string
		wantError        bool
	}{
		{name: "legacy result cursor", key: "result_turn", value: "675081"},
		{name: "unfinished cutover", key: "legacy_cutover_pending", value: "true", wantError: true},
		{name: "unknown setting", key: "unknown", value: "true", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.Control(t)
			if err := db.Exec(`CREATE TABLE control_settings (key text PRIMARY KEY, value text NOT NULL);
				INSERT INTO control_settings VALUES ('coordination_protocol','v3')`).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Exec(`INSERT INTO control_settings VALUES (?,?)`, tc.key, tc.value).Error; err != nil {
				t.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			err = alignSchema(pool, "control")
			if (err != nil) != tc.wantError {
				t.Fatalf("alignSchema error = %v, want error %t", err, tc.wantError)
			}
			var exists bool
			if err := db.Raw(`SELECT to_regclass(format('%I.control_settings', current_schema())) IS NOT NULL`).Scan(&exists).Error; err != nil || exists != tc.wantError {
				t.Fatalf("control_settings exists = %t, want %t, error = %v", exists, tc.wantError, err)
			}
		})
	}
}
