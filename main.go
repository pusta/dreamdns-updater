package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

type app struct {
	state   *State
	order   []string
	checkCh chan struct{}
}

// requestCheck asks the loop for an immediate check. Requests made while a
// check is already queued are dropped, and checks are at least a minute apart.
func (a *app) requestCheck() {
	select {
	case a.checkCh <- struct{}{}:
	default:
	}
}

func main() {
	defaultCfg := os.Getenv("CONFIG")
	if defaultCfg == "" {
		defaultCfg = "/config/config.json"
	}
	cfgPath := flag.String("config", defaultCfg, "path to config file (env CONFIG)")
	once := flag.Bool("once", false, "run a single check and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe the local web server and exit (for Docker HEALTHCHECK)")
	flag.Parse()

	log.SetFlags(log.LstdFlags)

	cfg, err := LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	if *healthcheck {
		os.Exit(runHealthcheck(cfg.Listen))
	}

	state, err := LoadState(cfg.StateFile)
	if err != nil {
		log.Printf("warning: could not read state %s: %v (starting fresh)", cfg.StateFile, err)
	}

	u := &Updater{cfg: cfg, dh: NewDreamHost(), state: state, getIP: PublicIPv4}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *once {
		u.Run(ctx)
		return
	}

	a := &app{state: state, checkCh: make(chan struct{}, 1)}
	for _, r := range cfg.Records {
		a.order = append(a.order, r.FQDN())
	}

	srv := &http.Server{Addr: cfg.Listen, Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Printf("status page listening on %s", cfg.Listen)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("web server: %v", err)
		}
	}()

	log.Printf("managing %d record(s), checking every %s", len(cfg.Records), cfg.interval)
	var lastRun time.Time
	for {
		lastRun = time.Now()
		u.Run(ctx)
		next := time.Now().Add(cfg.interval)
		state.SetNextRun(next)

		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = srv.Shutdown(shutdown)
			cancel()
			return
		case <-timer.C:
		case <-a.checkCh:
			timer.Stop()
			if wait := time.Minute - time.Since(lastRun); wait > 0 {
				log.Printf("manual check requested; waiting %s (rate limit)", wait.Round(time.Second))
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			} else {
				log.Printf("manual check requested")
			}
		}
	}
}

func runHealthcheck(listen string) int {
	addr := listen
	if len(addr) > 0 && addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
