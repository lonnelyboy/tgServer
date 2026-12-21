package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"telegram-cs-go/internal/core"
	"telegram-cs-go/internal/scenario"
)

func TestAdminFeaturesGetPut(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	mustWrite := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("config.json", `{
  "features": {"trx": true, "query": false, "ask_order": false, "payout_receipt": false, "rate": false, "fee": false, "channel": false},
  "order_no": {"min_len": 8, "max_len": 40},
  "eid": {"length": 32},
  "quick": {"commands": {"trx": "/trx", "query": "/query", "cu": "/cu"}}
}`)
	mustWrite("pack.yaml", "name: t\nid: t\nversion: 1\nentry:\n  config: config.json\n  decision_table: decision_table.yaml\n  prompt: prompt.txt\n  templates: templates.yaml\n")
	mustWrite("decision_table.yaml", "version: 1\nname: t\ntemplates: {}\nrules: []\n")
	mustWrite("prompt.txt", "x")
	mustWrite("templates.yaml", "ask_order_number: a\n")

	pack, err := scenario.LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Pack: pack, AdminToken: "adm"})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/features", nil)
	req.Header.Set("Authorization", "Bearer adm")
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	feats := got["features"].(map[string]any)
	if feats["trx"] != true || feats["query"] != false {
		t.Fatalf("features=%v", feats)
	}

	body, _ := json.Marshal(map[string]any{"query": true, "persist": true})
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPut, "/v1/admin/features", bytes.NewReader(body))
	req2.Header.Set("Authorization", "Bearer adm")
	req2.Header.Set("Content-Type", "application/json")
	s.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("PUT status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if !pack.FeatureEnabled(core.FeatureQuery) {
		t.Fatal("query should be on")
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	diskFeats := disk["features"].(map[string]any)
	if diskFeats["query"] != true {
		t.Fatalf("persisted features=%v", diskFeats)
	}
}
