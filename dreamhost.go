package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Client for the DreamHost REST API (https://developers.dreamhost.com/).
type DreamHost struct {
	BaseURL string
	HTTP    *http.Client
}

type DNSRecord struct {
	Name        string `json:"name"`   // relative to the zone, "@" for apex
	Domain      string `json:"domain"` // fully qualified
	Type        string `json:"type"`
	Value       string `json:"value"`
	IsProtected bool   `json:"isProtected"`
}

type task struct {
	TaskID string `json:"taskId"`
	Status string `json:"status"`
}

type apiError struct {
	Status        int
	Code          string `json:"code"`
	Message       string `json:"message"`
	CorrelationID string `json:"correlationId"`
	Details       []struct {
		Field   string `json:"field"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"details"`
	RequiredPermissions []string `json:"requiredPermissions"`
}

func (e *apiError) Error() string {
	msg := fmt.Sprintf("DreamHost API %d %s: %s", e.Status, e.Code, e.Message)
	for _, d := range e.Details {
		msg += fmt.Sprintf(" [%s: %s]", d.Field, d.Message)
	}
	if len(e.RequiredPermissions) > 0 {
		msg += fmt.Sprintf(" (API key needs permissions: %v)", e.RequiredPermissions)
	}
	return msg
}

func NewDreamHost() *DreamHost {
	return &DreamHost{
		BaseURL: "https://api.dreamhost.com",
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (d *DreamHost) do(ctx context.Context, key, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.BaseURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		e := &apiError{Status: resp.StatusCode}
		if json.Unmarshal(data, e) != nil || e.Message == "" {
			e.Message = string(bytes.TrimSpace(data))
			if len(e.Message) > 300 {
				e.Message = e.Message[:300]
			}
		}
		return e
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s %s response: %w", method, path, err)
		}
	}
	return nil
}

// ListA returns all A records in the zone.
func (d *DreamHost) ListA(ctx context.Context, key, domain string) ([]DNSRecord, error) {
	var resp struct {
		Data []DNSRecord `json:"data"`
	}
	path := "/v1/dns/" + url.PathEscape(domain) + "?type=A"
	if err := d.do(ctx, key, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

type aRecordInput struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Fields struct {
		IP string `json:"ip"`
	} `json:"fields"`
}

func newARecord(name, ip string) aRecordInput {
	r := aRecordInput{Name: name, Type: "A"}
	r.Fields.IP = ip
	return r
}

func (d *DreamHost) CreateA(ctx context.Context, key, domain, name, ip string) error {
	body := map[string]any{"records": []aRecordInput{newARecord(name, ip)}}
	var t task
	if err := d.do(ctx, key, http.MethodPost, "/v1/dns/"+url.PathEscape(domain), body, &t); err != nil {
		return err
	}
	return d.waitTask(ctx, key, t)
}

func (d *DreamHost) UpdateA(ctx context.Context, key, domain string, cur DNSRecord, ip string) error {
	body := map[string]any{
		"currentRecord": map[string]string{"name": cur.Name, "type": "A", "value": cur.Value},
		"newRecord":     newARecord(cur.Name, ip),
	}
	var t task
	if err := d.do(ctx, key, http.MethodPut, "/v1/dns/"+url.PathEscape(domain), body, &t); err != nil {
		return err
	}
	return d.waitTask(ctx, key, t)
}

// waitTask polls an async DNS task until it finishes. If it is still
// running after the timeout we return nil; the next check will verify it.
func (d *DreamHost) waitTask(ctx context.Context, key string, t task) error {
	deadline := time.Now().Add(90 * time.Second)
	for {
		switch t.Status {
		case "success":
			return nil
		case "failure", "died", "killed", "canceled":
			return fmt.Errorf("DreamHost task %s ended with status %q", t.TaskID, t.Status)
		}
		if t.TaskID == "" || time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		var next task
		if err := d.do(ctx, key, http.MethodGet, "/v1/tasks/"+url.PathEscape(t.TaskID), nil, &next); err != nil {
			return fmt.Errorf("check task %s: %w", t.TaskID, err)
		}
		if next.TaskID == "" {
			next.TaskID = t.TaskID
		}
		t = next
	}
}
