package wtree

import (
	"os"
	"strings"
	"testing"
)

func TestMigrationBootstrapBeforeRegistry(t *testing.T) {
	o, _, dest := migrationFixture(t)
	if _, err := defaultDependencies(o); err == nil || !strings.Contains(err.Error(), "migrate-config") {
		t.Fatalf("bootstrap: %v", err)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("registry destination created: %v", err)
	}
}
func TestMigrationCommandRejectsArguments(t *testing.T) {
	code, _, errOut := runCommand(Dependencies{}, "migrate-config", "extra")
	if code != 1 || !strings.Contains(errOut, "takes no arguments") {
		t.Fatalf("code=%d error=%q", code, errOut)
	}
}
