package fish

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"math/big"
	"strings"
	"time"

	"github.com/klppl/nubbe/plugin"
	"gopkg.in/irc.v4"
)

// FiSH DH1080 safe prime and generator, as used by FiSHLiM and stugan.
var dhPrime, _ = new(big.Int).SetString(
	"FBE1022E23D213E8ACFA9AE8B9DFADA3EA6B7AC7A7B7E95AB5EB2DF858921FEA"+
		"DE95E6AC7BE7DE6ADBAB8A783E7AF7A7FA6A2B7BEB1E72EAE2B72F9FA2BFB2A2"+
		"EFBEFAC868BADB3E828FA8BADFADA3E4CC1BE7E8AFE85E9698A783EB68FA07A7"+
		"7AB6AD7BEB618ACF9CA2897EB28A6189EFA07AB99A8A7FA9AE299EFA7BA66DEA"+
		"FEFBEFBF0B7D8B", 16)

var (
	dhOne       = big.NewInt(1)
	dhGenerator = big.NewInt(2)
	dhUpper     = new(big.Int).Sub(dhPrime, dhOne)
)

func dhEncode(bytes []byte) string {
	s := base64.RawStdEncoding.EncodeToString(bytes)
	if len(bytes)%3 == 0 {
		s += "A"
	}
	return s
}

func dhPeer(s string) *big.Int {
	if len(s) > 181 {
		return nil
	}
	if len(s)%4 == 1 && strings.HasSuffix(s, "A") {
		s = strings.TrimSuffix(s, "A")
	}
	bytes, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil || len(bytes) > 135 {
		return nil
	}
	peer := new(big.Int).SetBytes(bytes)
	if peer.Cmp(dhOne) <= 0 || peer.Cmp(dhUpper) >= 0 {
		return nil
	}
	return peer
}

func dhPair() (secret, pub *big.Int) {
	for {
		var raw [135]byte
		rand.Read(raw[:])
		secret = new(big.Int).SetBytes(raw[:])
		pub = new(big.Int).Exp(dhGenerator, secret, dhPrime)
		if pub.Cmp(dhOne) > 0 && pub.Cmp(dhUpper) < 0 {
			return
		}
	}
}

func dhKey(secret, peer *big.Int) string {
	hash := sha256.Sum256(new(big.Int).Exp(peer, secret, dhPrime).Bytes())
	return dhEncode(hash[:])
}

const (
	defaultIncomingUserLimit = 8
	defaultIncomingPeerLimit = 3
	defaultIncomingWindow    = time.Minute
	maxRateBuckets           = 1024
)

type peerRateKey struct {
	user, network, target string
}

type exchange struct {
	user, network, peer   string
	command, public, mode string
}

type exchangeID struct{ user, network, target string }
type pendingExchange struct {
	secret, public *big.Int
	expires        time.Time
}

func exchangeCommand(text string) string {
	command, _, _ := strings.Cut(text, " ")
	switch strings.TrimSuffix(command, "_CBC") {
	case "DH1080_INIT", "DH1080_FINISH":
		return command
	default:
		return ""
	}
}

func (f *fish) onExchange(ev *plugin.MessageEvent, target string, channel bool, text string) bool {
	command := exchangeCommand(text)
	if command == "" || channel || ev.Msg.Prefix == nil {
		return false
	}
	peer := ev.Msg.Prefix.Name
	if !validTarget(peer) || ev.Msg.Prefix.User == "" || (ev.Nick != "" && targetKey(target) != targetKey(ev.Nick)) {
		return true
	}
	args := strings.Fields(text)
	if len(args) < 2 || len(args) > 3 || (len(args) == 3 && args[2] != "CBC") {
		return true
	}
	mode := "ecb"
	if strings.HasSuffix(command, "_CBC") || len(args) == 3 {
		mode = "cbc"
	}
	if !f.allowIncoming(ev.User, ev.Network, peer) {
		if ev.Host != nil && ev.Host.Logger() != nil {
			ev.Host.Logger().Debug("fish: rate-limited incoming key exchange",
				"user", ev.User, "network", ev.Network, "peer", peer)
		}
		return true
	}
	if !f.queue(exchange{
		user: ev.User, network: ev.Network, peer: peer,
		command: strings.TrimSuffix(command, "_CBC"), public: args[1], mode: mode,
	}) {
		notify(ev.Host, ev.User, ev.Network, "FiSH exchange queue is full.")
	}
	return true
}

func (f *fish) now() time.Time {
	if f.nowFn != nil {
		return f.nowFn()
	}
	return time.Now()
}

func pruneTimes(ts []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return ts
	}
	return append([]time.Time(nil), ts[i:]...)
}

func (f *fish) allowIncoming(user, network, peer string) bool {
	userLimit := f.incomingUserLimit
	if userLimit <= 0 {
		userLimit = defaultIncomingUserLimit
	}
	peerLimit := f.incomingPeerLimit
	if peerLimit <= 0 {
		peerLimit = defaultIncomingPeerLimit
	}
	window := f.incomingWindow
	if window <= 0 {
		window = defaultIncomingWindow
	}

	now := f.now()
	cutoff := now.Add(-window)
	pk := peerRateKey{user: user, network: network, target: targetKey(peer)}

	f.rateMu.Lock()
	defer f.rateMu.Unlock()

	if f.userRates == nil {
		f.userRates = make(map[string][]time.Time)
	}
	if f.peerRates == nil {
		f.peerRates = make(map[peerRateKey][]time.Time)
	}

	uTimes := pruneTimes(f.userRates[user], cutoff)
	if len(uTimes) >= userLimit {
		f.userRates[user] = uTimes
		return false
	}

	pTimes := pruneTimes(f.peerRates[pk], cutoff)
	if len(pTimes) >= peerLimit {
		f.peerRates[pk] = pTimes
		return false
	}

	if _, exists := f.userRates[user]; !exists && len(f.userRates) >= maxRateBuckets {
		for k, ts := range f.userRates {
			if pruned := pruneTimes(ts, cutoff); len(pruned) == 0 {
				delete(f.userRates, k)
			} else {
				f.userRates[k] = pruned
			}
		}
		if len(f.userRates) >= maxRateBuckets {
			return false
		}
	}
	if _, exists := f.peerRates[pk]; !exists && len(f.peerRates) >= maxRateBuckets {
		for k, ts := range f.peerRates {
			if pruned := pruneTimes(ts, cutoff); len(pruned) == 0 {
				delete(f.peerRates, k)
			} else {
				f.peerRates[k] = pruned
			}
		}
		if len(f.peerRates) >= maxRateBuckets {
			return false
		}
	}

	f.userRates[user] = append(uTimes, now)
	f.peerRates[pk] = append(pTimes, now)
	return true
}

func (f *fish) queue(req exchange) bool {
	select {
	case f.exchanges <- req:
		return true
	default:
		return false
	}
}

func (f *fish) runExchanges(ctx context.Context) {
	pending := make(map[exchangeID]pendingExchange)
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-f.exchanges:
			now := time.Now()
			for id, entry := range pending {
				if !now.Before(entry.expires) {
					delete(pending, id)
				}
			}
			f.handleExchange(ctx, req, pending, now)
		}
	}
}

func (f *fish) handleExchange(ctx context.Context, req exchange, pending map[exchangeID]pendingExchange, now time.Time) {
	host := f.host.Get()
	id := exchangeID{req.user, req.network, targetKey(req.peer)}
	notifyPeer := func(text string) { notify(host, req.user, req.network, text) }
	if !host.Enabled(req.user, req.network) {
		return
	}
	send := func(command string, pub *big.Int, mode string) bool {
		text := command + " " + dhEncode(pub.Bytes())
		if mode == "cbc" {
			text += " CBC"
		}
		err := host.SendToUpstream(req.user, req.network, &irc.Message{
			Command: "NOTICE", Params: []string{req.peer, text},
		})
		if err != nil {
			notifyPeer("Could not send FiSH key exchange to " + req.peer)
		}
		return err == nil
	}
	if req.command == "start" {
		if _, exists := pending[id]; exists || len(pending) >= 1024 {
			notifyPeer("FiSH exchange already pending or at capacity.")
			return
		}
		secret, pub := dhPair()
		if send("DH1080_INIT", pub, "cbc") {
			pending[id] = pendingExchange{secret: secret, public: pub, expires: now.Add(2 * time.Minute)}
		}
		return
	}
	peer := dhPeer(req.public)
	if peer == nil {
		notifyPeer("Rejected invalid FiSH public key from " + req.peer)
		return
	}

	policy := host.Setting(req.user, req.network, "accept-keyx")
	if policy == "" {
		policy = "new-cbc"
	}

	entry, waiting := pending[id]
	var secret, pub *big.Int
	if req.command == "DH1080_FINISH" {
		if !waiting {
			return
		}
		if req.mode != "cbc" && policy != "any" {
			delete(pending, id)
			notifyPeer("Rejected FiSH ECB downgrade from " + req.peer + " (CBC required).")
			return
		}
		secret = entry.secret
	} else {
		// If both parties initiate, the smaller public key remains the initiator.
		if waiting && entry.public.Cmp(peer) <= 0 {
			return
		}
		if !waiting {
			if policy == "off" {
				notifyPeer("Ignored unsolicited FiSH key exchange from " + req.peer + " (accept-keyx is off).")
				return
			}
			if req.mode != "cbc" && policy != "any" {
				notifyPeer("Rejected FiSH ECB key exchange from " + req.peer + " (CBC required).")
				return
			}
			if _, existingKey := lookup(host, req.user, req.network, req.peer); existingKey != "" && policy == "new-cbc" {
				notifyPeer("Ignored unsolicited FiSH key exchange from " + req.peer + ": a key already exists.")
				return
			}
		} else if req.mode != "cbc" && policy != "any" {
			delete(pending, id)
			notifyPeer("Rejected FiSH ECB downgrade from " + req.peer + " (CBC required).")
			return
		}
		secret, pub = dhPair()
	}
	if err := setKey(ctx, host, req.user, req.network, req.peer, req.mode, dhKey(secret, peer)); err != nil {
		notifyPeer("Could not store FiSH key for " + req.peer)
		return
	}
	delete(pending, id)
	if pub != nil && !send("DH1080_FINISH", pub, req.mode) {
		return
	}
	notifyPeer("FiSH " + strings.ToUpper(req.mode) + " key established with " + req.peer)
}
