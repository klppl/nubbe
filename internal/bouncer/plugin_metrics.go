package bouncer

import (
	"errors"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/klppl/nubbe/plugin"
)

type promPluginCounter struct {
	c prometheus.Counter
}

func (p promPluginCounter) Inc()         { p.c.Inc() }
func (p promPluginCounter) Add(n uint64) { p.c.Add(float64(n)) }

// pluginMetrics caches Prometheus counters registered by plugins on a Server
// so plugin reloads and reconfigurations reuse the same collector without
// duplicate-registration errors.
type pluginMetrics struct {
	mu       sync.Mutex
	counters map[string]prometheus.Counter
}

func (m *pluginMetrics) counter(reg prometheus.Registerer, pluginName, name, help string) plugin.Counter {
	full, ok := plugin.MetricName(pluginName, name)
	if !ok {
		return plugin.NoopCounter()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.counters == nil {
		m.counters = make(map[string]prometheus.Counter)
	}
	if existing, ok := m.counters[full]; ok {
		return promPluginCounter{c: existing}
	}

	c := prometheus.NewCounter(prometheus.CounterOpts{
		Name: full,
		Help: help,
	})
	if reg != nil {
		if err := reg.Register(c); err != nil {
			var are prometheus.AlreadyRegisteredError
			if errors.As(err, &are) {
				if existing, ok := are.ExistingCollector.(prometheus.Counter); ok {
					c = existing
				} else {
					return plugin.NoopCounter()
				}
			} else {
				return plugin.NoopCounter()
			}
		}
	}
	m.counters[full] = c
	return promPluginCounter{c: c}
}
