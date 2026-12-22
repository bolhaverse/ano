package main

import (
	"context"
	"log"
	"time"

	"gitlab.gutocarvalho.net/open/base/goweb/api"
	"gitlab.gutocarvalho.net/open/base/goweb/metrics"
)

// newMetrics is what the ANO_METRICS_LISTEN listener shows: the requests by route, never by path.
func (s *server) newMetrics() *metrics.Registry {
	m := metrics.New("ano", version)
	if s.st != nil {
		m.Health(s.dbHealth(s.st))
	}
	return m
}

// dbHealth says whether the app's own database answers.
func (s *server) dbHealth(st *store) func(context.Context) api.Health {
	return func(ctx context.Context) api.Health {
		c := api.Check{Status: api.StatusOK, At: api.Time(time.Now())}
		if err := st.db.PingContext(ctx); err != nil {
			log.Printf("health: database: %v", err)
			c = api.Check{Status: api.StatusDown}
		}
		return api.Health{App: "ano", Version: version, Checks: map[string]api.Check{"database": c}}
	}
}
