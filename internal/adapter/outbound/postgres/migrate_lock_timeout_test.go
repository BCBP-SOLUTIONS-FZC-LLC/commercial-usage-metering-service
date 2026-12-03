package postgres

import "testing"

func TestWithMigrationLockTimeout(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"url", "postgres://u:p@h:5432/db?sslmode=disable", "postgres://u:p@h:5432/db?options=--lock_timeout%3D10s&sslmode=disable"},
		{"operator options are kept", "postgres://h/db?options=-c%20search_path%3Dx", "postgres://h/db?options=-c%20search_path%3Dx"},
		{"key=value form is untouched", "host=h dbname=db", "host=h dbname=db"},
	} {
		if got := withMigrationLockTimeout(c.in); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
