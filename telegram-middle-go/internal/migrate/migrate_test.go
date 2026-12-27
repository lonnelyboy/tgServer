package migrate

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

type fakeExecer struct {
	scripts []string
	failAt  int // 1-based；0 = 不失败
}

func (f *fakeExecer) ExecScript(_ context.Context, script string) error {
	if f.failAt > 0 && len(f.scripts)+1 == f.failAt {
		return errors.New("boom")
	}
	f.scripts = append(f.scripts, script)
	return nil
}

func TestEmbeddedScriptsOrdered(t *testing.T) {
	names, err := Scripts()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"001_schema.sql",
		"002_partition_maintenance.sql",
		"003_settings.sql",
		"004_media.sql",
		"005_gateway.sql",
		"006_admin.sql",
		"007_log_msg_ts.sql",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("scripts = %v, want %v", names, want)
	}
}

func TestRunExecutesAllInOrderAndLogs(t *testing.T) {
	fx := &fakeExecer{}
	var logs []string
	err := Run(context.Background(), fx, func(format string, args ...any) { logs = append(logs, format) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(fx.scripts) != 7 {
		t.Fatalf("executed %d scripts", len(fx.scripts))
	}
	if !strings.Contains(fx.scripts[0], "CREATE TABLE IF NOT EXISTS tg_accounts") {
		t.Fatalf("first script should be 001_schema.sql, got %.80q", fx.scripts[0])
	}
	if !strings.Contains(fx.scripts[6], "msg_ts_ms") {
		t.Fatalf("last script should be 007_log_msg_ts.sql, got %.80q", fx.scripts[6])
	}
	if len(logs) != 7 || logs[0] != "[migrate] applied %s" {
		t.Fatalf("logs = %v", logs)
	}
	// nil logf 允许
	if err := Run(context.Background(), &fakeExecer{}, nil); err != nil {
		t.Fatalf("Run(nil logf): %v", err)
	}
}

func TestRunStopsOnError(t *testing.T) {
	fx := &fakeExecer{failAt: 3}
	err := Run(context.Background(), fx, nil)
	if err == nil {
		t.Fatal("Run should fail")
	}
	if !strings.Contains(err.Error(), "003_settings.sql") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("error should name failing script and cause: %v", err)
	}
	if len(fx.scripts) != 2 {
		t.Fatalf("should stop after failure, executed %d", len(fx.scripts))
	}
}
