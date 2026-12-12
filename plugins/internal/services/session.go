// Package services shares IRC services session helpers across plugins.
package services

import (
	"crypto/sha256"
	"time"

	"github.com/klppl/nubbe/plugin"
	"gopkg.in/irc.v4"
)

const (
	EchoTTL   = 30 * time.Second
	MaxEchoes = 32
)

// Echoes tracks hashes of recently sent messages so echo-message copies of
// service requests containing credentials can be suppressed.
type Echoes []echoEntry

type echoEntry struct {
	hash    [32]byte
	expires time.Time
}

func (s *Echoes) pruneEchoes(now time.Time) {
	if len((*s)) == 0 {
		return
	}
	kept := (*s)[:0]
	for _, e := range *s {
		if now.Before(e.expires) {
			kept = append(kept, e)
		}
	}
	(*s) = kept
}

func (s *Echoes) Record(text string, now time.Time) {
	s.pruneEchoes(now)
	if len((*s)) >= MaxEchoes {
		(*s) = (*s)[1:]
	}
	(*s) = append((*s), echoEntry{
		hash:    sha256.Sum256([]byte(text)),
		expires: now.Add(EchoTTL),
	})
}

func (s *Echoes) Consume(text string, now time.Time) bool {
	s.pruneEchoes(now)
	sum := sha256.Sum256([]byte(text))
	for i, e := range *s {
		if e.hash == sum {
			(*s) = append((*s)[:i], (*s)[i+1:]...)
			return true
		}
	}
	return false
}

// Send records a service request before forwarding it upstream.
func (s *Echoes) Send(host plugin.Host, user, network, target, text string, now time.Time) error {
	s.Record(text, now)
	return host.SendToUpstream(user, network, &irc.Message{Command: "PRIVMSG", Params: []string{target, text}})
}

// StopTimer cancels and clears a session timer.
func StopTimer(timer **time.Timer) {
	if *timer != nil {
		(*timer).Stop()
		*timer = nil
	}
}

// ReleaseJoins releases and clears the held joins for a session.
func ReleaseJoins(release *func()) {
	if *release != nil {
		(*release)()
		*release = nil
	}
}
