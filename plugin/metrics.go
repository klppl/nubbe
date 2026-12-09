package plugin

import "strings"

// Counter is a monotonically increasing plugin metric exported to Prometheus
// (named nubbe_plugin_<plugin>_<name>). Implementations must be safe for
// concurrent use.
type Counter interface {
	Inc()
	Add(n uint64)
}

type noopCounter struct{}

func (noopCounter) Inc()       {}
func (noopCounter) Add(uint64) {}

// NoopCounter returns a Counter that discards all increments.
func NoopCounter() Counter { return noopCounter{} }

// MetricName builds the canonical Prometheus metric name
// "nubbe_plugin_<plugin>_<name>", returning ("", false) if either component
// cannot be normalized into a valid Prometheus identifier segment.
func MetricName(pluginName, metricName string) (string, bool) {
	p := sanitizeMetricPart(pluginName)
	n := sanitizeMetricPart(metricName)
	if p == "" || n == "" {
		return "", false
	}
	return "nubbe_plugin_" + p + "_" + n, true
}

func sanitizeMetricPart(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	prevUnderscore := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteByte(c)
			prevUnderscore = false
		case c == '_' || c == '-':
			if b.Len() > 0 && !prevUnderscore {
				b.WriteByte('_')
				prevUnderscore = true
			}
		default:
			return ""
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return ""
	}
	return out
}
