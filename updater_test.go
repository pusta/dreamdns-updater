package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeDreamHost is an in-memory stand-in for the DreamHost /v1/dns API.
type fakeDreamHost struct {
	mu      sync.Mutex
	records map[string][]DNSRecord // zone -> A records
	writes  int
	authErr bool
}

func (f *fakeDreamHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer test-key" || f.authErr {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"code":"unauthorized","message":"Authentication is required.","correlationId":"x"}`))
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/tasks/") {
		_, _ = w.Write([]byte(`{"taskId":"1","status":"success"}`))
		return
	}
	zone := strings.TrimPrefix(r.URL.Path, "/v1/dns/")
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("type") != "A" {
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": f.records[zone]})
	case http.MethodPost:
		var body struct{ Records []aRecordInput }
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, in := range body.Records {
			fq := zone
			if in.Name != "@" {
				fq = in.Name + "." + zone
			}
			f.records[zone] = append(f.records[zone], DNSRecord{Name: in.Name, Domain: fq, Type: "A", Value: in.Fields.IP})
		}
		f.writes++
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"taskId":"1","status":"scheduled"}`))
	case http.MethodPut:
		var body struct {
			CurrentRecord struct{ Name, Type, Value string }
			NewRecord     aRecordInput
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		found := false
		for i, rec := range f.records[zone] {
			if rec.Name == body.CurrentRecord.Name && rec.Value == body.CurrentRecord.Value {
				f.records[zone][i].Value = body.NewRecord.Fields.IP
				found = true
			}
		}
		if !found {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"code":"not_found","message":"record not found","correlationId":"x"}`))
			return
		}
		f.writes++
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"taskId":"1","status":"success"}`))
	}
}

func setup(t *testing.T, fake *fakeDreamHost, ip *string) (*Updater, *State) {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	cfg := &Config{
		StateFile: filepath.Join(t.TempDir(), "state.json"),
		Records: []RecordConfig{
			{Domain: "example.com", Host: "@", APIKey: "test-key"},
			{Domain: "example.com", Host: "home", APIKey: "test-key"},
			{Domain: "example.org", Host: "vpn", APIKey: "test-key"},
		},
	}
	st, _ := LoadState(cfg.StateFile)
	dh := NewDreamHost()
	dh.BaseURL = srv.URL
	return &Updater{cfg: cfg, dh: dh, state: st, getIP: func(context.Context, []string) (string, error) { return *ip, nil }}, st
}

func TestUpdateCycle(t *testing.T) {
	fake := &fakeDreamHost{records: map[string][]DNSRecord{
		"example.com": {
			{Name: "@", Domain: "example.com", Type: "A", Value: "198.51.100.1"},
			{Name: "home", Domain: "home.example.com", Type: "A", Value: "203.0.113.5"},
			{Name: "other", Domain: "other.example.com", Type: "A", Value: "198.51.100.9"},
		},
	}}
	ip := "203.0.113.5"
	u, st := setup(t, fake, &ip)

	u.Run(context.Background())
	snap := st.Snapshot([]string{"example.com", "home.example.com", "vpn.example.org"})
	want := []struct {
		ip      string
		changes int
		status  string
	}{{"203.0.113.5", 1, "updated"}, {"203.0.113.5", 0, "ok"}, {"203.0.113.5", 1, "created"}}
	for i, w := range want {
		r := snap.Records[i]
		if r.CurrentIP != w.ip || r.Changes != w.changes || r.Status != w.status {
			t.Errorf("run1 %s = %+v, want %+v", r.FQDN, r, w)
		}
	}
	if fake.records["example.com"][2].Value != "198.51.100.9" {
		t.Errorf("unrelated record was modified")
	}

	// Same IP: no writes.
	before := fake.writes
	u.Run(context.Background())
	if fake.writes != before {
		t.Errorf("expected no writes when IP unchanged, got %d", fake.writes-before)
	}

	// IP changes: every record updated once more.
	ip = "192.0.2.77"
	u.Run(context.Background())
	snap = st.Snapshot([]string{"example.com", "home.example.com", "vpn.example.org"})
	for i, wantChanges := range []int{2, 1, 2} {
		r := snap.Records[i]
		if r.CurrentIP != ip || r.Changes != wantChanges || r.Status != "updated" {
			t.Errorf("run3 %s = %+v", r.FQDN, r)
		}
	}

	// State survives a reload.
	st2, err := LoadState(u.cfg.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := st2.Snapshot([]string{"example.com"}).Records[0].Changes; got != 2 {
		t.Errorf("reloaded changes = %d, want 2", got)
	}
}

func TestAPIErrorShownPerRecord(t *testing.T) {
	fake := &fakeDreamHost{records: map[string][]DNSRecord{}, authErr: true}
	ip := "203.0.113.5"
	u, st := setup(t, fake, &ip)
	u.Run(context.Background())
	r := st.Snapshot([]string{"home.example.com"}).Records[0]
	if r.Status != "error" || !strings.Contains(r.Error, "401") {
		t.Errorf("got %+v", r)
	}
}

func TestWebPage(t *testing.T) {
	fake := &fakeDreamHost{records: map[string][]DNSRecord{}}
	ip := "203.0.113.5"
	u, st := setup(t, fake, &ip)
	u.Run(context.Background())
	a := &app{state: st, order: []string{"example.com", "home.example.com"}, checkCh: make(chan struct{}, 1)}
	rec := httptest.NewRecorder()
	a.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	body := rec.Body.String()
	for _, s := range []string{"home.example.com", "203.0.113.5", "created"} {
		if !strings.Contains(body, s) {
			t.Errorf("page missing %q", s)
		}
	}
	if strings.Contains(body, "test-key") {
		t.Error("page leaks API key")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigNormalization(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	t.Setenv("DH_KEY", "abc")
	writeFile(t, p, `{"api_key":"${DH_KEY}","records":[{"domain":"Example.com.","host":"home.example.com"},{"domain":"example.com","host":""}]}`)
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Records[0].Host != "home" || c.Records[0].Domain != "example.com" || c.Records[0].APIKey != "abc" {
		t.Errorf("got %+v", c.Records[0])
	}
	if c.Records[1].Host != "@" || c.Records[1].FQDN() != "example.com" {
		t.Errorf("got %+v", c.Records[1])
	}
	if c.interval.String() != "1h0m0s" {
		t.Errorf("interval %s", c.interval)
	}
}
