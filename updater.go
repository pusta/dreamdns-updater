package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
)

type Updater struct {
	cfg   *Config
	dh    *DreamHost
	state *State
	getIP func(ctx context.Context, sources []string) (string, error)
}

// Run checks the public IP and brings every configured record in line with it.
func (u *Updater) Run(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	ip, err := u.getIP(ctx, u.cfg.IPSources)
	if err != nil {
		log.Printf("could not determine public IP: %v", err)
		u.save(func(p *persisted) {
			p.LastRun = time.Now()
			p.LastError = "could not determine public IP: " + err.Error()
		})
		return
	}
	u.save(func(p *persisted) {
		if p.PublicIP != "" && p.PublicIP != ip {
			log.Printf("public IP changed: %s -> %s", p.PublicIP, ip)
		}
		p.PublicIP = ip
		p.LastError = ""
	})

	// One list call per (domain, key) pair.
	type group struct{ domain, key string }
	groups := map[group][]RecordConfig{}
	var order []group
	for _, r := range u.cfg.Records {
		g := group{r.Domain, r.APIKey}
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], r)
	}

	for _, g := range order {
		existing, err := u.dh.ListA(ctx, g.key, g.domain)
		if err != nil {
			log.Printf("%s: list records: %v", g.domain, err)
			for _, r := range groups[g] {
				u.setRecord(r, func(rs *RecordState) { rs.Status, rs.Error = "error", err.Error() })
			}
			continue
		}
		for _, r := range groups[g] {
			u.syncRecord(ctx, r, existing, ip)
		}
	}

	u.save(func(p *persisted) { p.LastRun = time.Now() })
}

func (u *Updater) syncRecord(ctx context.Context, r RecordConfig, existing []DNSRecord, ip string) {
	var matches []DNSRecord
	for _, e := range existing {
		if strings.EqualFold(e.Name, r.Host) || strings.EqualFold(strings.TrimSuffix(e.Domain, "."), r.FQDN()) {
			matches = append(matches, e)
		}
	}

	fail := func(err error) {
		log.Printf("%s: %v", r.FQDN(), err)
		u.setRecord(r, func(rs *RecordState) { rs.Status, rs.Error = "error", err.Error() })
	}

	switch {
	case len(matches) == 0:
		log.Printf("%s: no A record, creating -> %s", r.FQDN(), ip)
		if err := u.dh.CreateA(ctx, r.APIKey, r.Domain, r.Host, ip); err != nil {
			fail(fmt.Errorf("create: %w", err))
			return
		}
		u.changed(r, ip, "created")

	case containsValue(matches, ip):
		u.setRecord(r, func(rs *RecordState) {
			rs.CurrentIP, rs.Status, rs.Error = ip, "ok", ""
			if len(matches) > 1 {
				rs.Error = fmt.Sprintf("note: %d A records exist for this name", len(matches))
			}
		})

	case len(matches) > 1:
		fail(fmt.Errorf("%d A records exist for this name and none match %s; remove the extras in the DreamHost panel", len(matches), ip))

	case matches[0].IsProtected:
		u.setRecord(r, func(rs *RecordState) { rs.CurrentIP = matches[0].Value })
		fail(fmt.Errorf("record is managed by DreamHost (protected) and can't be changed; remove hosting for this name first"))

	default:
		old := matches[0].Value
		log.Printf("%s: updating %s -> %s", r.FQDN(), old, ip)
		if err := u.dh.UpdateA(ctx, r.APIKey, r.Domain, matches[0], ip); err != nil {
			u.setRecord(r, func(rs *RecordState) { rs.CurrentIP = old })
			fail(fmt.Errorf("update: %w", err))
			return
		}
		u.changed(r, ip, "updated")
	}
}

func containsValue(rs []DNSRecord, ip string) bool {
	for _, r := range rs {
		if r.Value == ip {
			return true
		}
	}
	return false
}

func (u *Updater) changed(r RecordConfig, ip, status string) {
	u.setRecord(r, func(rs *RecordState) {
		rs.CurrentIP = ip
		rs.Changes++
		rs.LastChange = time.Now()
		rs.Status, rs.Error = status, ""
	})
}

func (u *Updater) setRecord(r RecordConfig, fn func(*RecordState)) {
	u.save(func(p *persisted) {
		rs, ok := p.Records[r.FQDN()]
		if !ok {
			rs = &RecordState{FQDN: r.FQDN()}
			p.Records[r.FQDN()] = rs
		}
		rs.LastCheck = time.Now()
		fn(rs)
	})
}

func (u *Updater) save(fn func(*persisted)) {
	if err := u.state.Update(fn); err != nil {
		log.Printf("warning: could not save state to %s: %v", u.cfg.StateFile, err)
	}
}
