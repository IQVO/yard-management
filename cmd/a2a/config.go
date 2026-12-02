package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Environment variables of the A2A process.
const (
	envAgentAddr   = "A2A_ADDR"
	envAgentURL    = "A2A_AGENT_URL"
	envDatabaseURL = "DATABASE_URL"
	envDrainDelay  = "SHUTDOWN_DRAIN_DELAY"
	envLogLevel    = "LOG_LEVEL"

	defaultA2AAddr   = ":8093"
	defaultDrainWait = 5 * time.Second
)

// config is the validated environment of the A2A process.
type config struct {
	addr       string
	agentURL   string
	drainDelay time.Duration
	logLevel   string
}

// loadConfig reads and validates the environment before anything is opened.
// DATABASE_URL and A2A_AGENT_URL are required (fleet decision 2026-10-17: no
// in-memory mode): a missing one is a boot error that names it, and every
// problem is reported together. DATABASE_URL itself is read by the Postgres
// adapter (it also honours MIGRATIONS_DATABASE_URL); only its presence is
// checked here. A2A_AGENT_URL is the absolute http(s) URL the Agent Card
// advertises: the card is the discovery contract, so a relative or schemeless
// URL is refused at boot, never silently served.
//
// There is no KAFKA_BROKERS: this binary starts no relay and no consumer. The
// write skill enqueues its event in the transactional outbox, in the unit of
// work of the move, and cmd/relay drains it (ADR 0020).
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		addr: defaultA2AAddr, drainDelay: defaultDrainWait, logLevel: getenv(envLogLevel),
		agentURL: strings.TrimSpace(getenv(envAgentURL)),
	}
	var problems []error
	if strings.TrimSpace(getenv(envDatabaseURL)) == "" {
		problems = append(problems, fmt.Errorf("%s is required: the A2A agent runs on Postgres only (there is no in-memory mode)", envDatabaseURL))
	}
	if err := checkAgentURL(cfg.agentURL); err != nil {
		problems = append(problems, err)
	}
	if v := getenv(envAgentAddr); v != "" {
		cfg.addr = v
	}
	if v := getenv(envDrainDelay); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			problems = append(problems, fmt.Errorf("%s %q is not a non-negative duration", envDrainDelay, v))
		} else {
			cfg.drainDelay = d
		}
	}
	return cfg, errors.Join(problems...)
}

// checkAgentURL validates A2A_AGENT_URL: an absolute http(s) URL.
func checkAgentURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("%s is required: the Agent Card must advertise the absolute URL of this agent's JSON-RPC endpoint (ADR 0020), e.g. http://<release>-a2a.<ns>.svc.cluster.local:8093/", envAgentURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s=%q is not an absolute http(s) URL: the Agent Card must advertise the endpoint clients dial (ADR 0020)", envAgentURL, raw)
	}
	return nil
}
