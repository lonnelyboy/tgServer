package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"telegram-cs-go/internal/config"
)

func TestUsageOnUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"help"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(out.String(), "migrate|api|scheduler|worker|dev") {
		t.Fatalf("usage output = %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr should be empty: %q", errOut.String())
	}
}

func TestNoArgsPrintsUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut); code != 0 || !strings.Contains(out.String(), "用法") {
		t.Fatalf("code=%d out=%q", code, out.String())
	}
}

func TestMigrateRequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	var out, errOut bytes.Buffer
	code := run([]string{"migrate"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(errOut.String(), "缺少环境变量 DATABASE_URL") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestWorkerCommandRunsTickAndStopsOnCancel(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	cfg := configFromMap(map[string]string{"WORKER_INTERVAL_MS": "20"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- cmdWorker(ctx, cfg, &out, &errOut) }()
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "[worker] started") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cmdWorker error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cmdWorker did not stop on ctx cancel")
	}
	if !strings.Contains(out.String(), "[worker] started interval=20ms model=qwen2.5vl:7b repo=memory") {
		t.Fatalf("stdout = %q", out.String())
	}
	if strings.Contains(errOut.String(), "tick error") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestSchedulerCommandRunsTickAndStopsOnCancel(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	cfg := configFromMap(map[string]string{"SCHEDULER_INTERVAL_MS": "20"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- cmdScheduler(ctx, cfg, &out, &errOut) }()
	// 等启动日志出现（最多 2s）
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "[scheduler] started") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cmdScheduler error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cmdScheduler did not stop on ctx cancel")
	}
	if !strings.Contains(out.String(), "[scheduler] started interval=20ms repo=memory") {
		t.Fatalf("stdout = %q", out.String())
	}
	if strings.Contains(errOut.String(), "tick error") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}

func TestLoadPackEmbeddedAndDir(t *testing.T) {
	cfg := configFromMap(map[string]string{})
	p, err := loadPack(cfg)
	if err != nil {
		t.Fatalf("embedded pack: %v", err)
	}
	if p.ID != "pix" || p.Version != "3.0.0" {
		t.Fatalf("embedded pack meta: %s@%s", p.ID, p.Version)
	}

	dirCfg := configFromMap(map[string]string{"PACK_DIR": "../../scenario-packs/pix"})
	p2, err := loadPack(dirCfg)
	if err != nil {
		t.Fatalf("dir pack: %v", err)
	}
	if p2.ID != "pix" || p2.Config.Quick.Commands.Trx != "/trx" {
		t.Fatalf("dir pack meta: %+v", p2)
	}

	bad := configFromMap(map[string]string{"PACK": "no_such_pack"})
	if _, err := loadPack(bad); err == nil || !strings.Contains(err.Error(), "no_such_pack") {
		t.Fatalf("expected error for unknown pack, got %v", err)
	}
}

func configFromMap(m map[string]string) config.Config {
	return config.FromEnv(func(k string) string { return m[k] })
}
