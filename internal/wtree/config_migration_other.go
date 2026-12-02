//go:build !linux && !darwin

package wtree

import (
	"context"
	"errors"
)

type migrationOptions struct{}

func currentMigrationOptions() migrationOptions { return migrationOptions{} }
func migrationPreflight(migrationOptions) error { return nil }
func acquireConfigMigrationLock(context.Context, migrationOptions) (func(), error) {
	return func() {}, nil
}
func MigrateConfig(context.Context) error {
	return errors.New("migrate-config is only available on macOS")
}
