//go:build windows && amd64

package packet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tungsten/internal/instance"
	"tungsten/internal/udpport"
)

const (
	maxFlows         = 32768
	fragmentLifetime = 30 * time.Second
	udpIdle          = 2 * time.Minute
)

type packetWire interface {
	inject([]byte, *divertAddress) error
	fixChecksums([]byte, *divertAddress) bool
}

type flowState struct {
	checking    bool // pending UDP owner confirmation, protected by Capture.mu
	flow        Flow
	route       Route
	ctx         context.Context
	cancel      context.CancelFunc
	addr        divertAddress
	iface       atomic.Uint64
	last        atomic.Int64
	udpReply    atomic.Int64
	created     int64
	synAck      atomic.Uint64 // server sequence + 1 before wrap, zero until SYN-ACK
	initialSeq  uint32
	synData     uint16
	hasSYN      bool
	established atomic.Bool
	closed      bool // protected by Capture.mu
	finished    bool // relay ended; retain briefly for final TCP packets
	terminated  bool // permit only empty TCP close packets from the old stack
}

// A SYN consumes one sequence number. It may also carry data. Unsigned
// subtraction keeps the comparison valid across a sequence number wrap.
func (s *flowState) matchesSYN(next uint32) bool {
	return next-s.initialSeq-1 <= uint32(s.synData)
}

func touch(last *atomic.Int64, now int64) {
	// Updating the idle clock at most once per second avoids a write on every packet.
	if previous := last.Load(); previous == 0 || now-previous >= int64(time.Second) {
		last.Store(now)
	}
}

func (s *flowState) address() divertAddress {
	a := s.addr
	binary.LittleEndian.PutUint64(a.Data[:8], s.iface.Load())
	return a
}

type fragmentState struct {
	key  flowKey
	flow *flowState
	addr divertAddress
	at   int64
}

// Capture owns the WinDivert handles and the in-memory stack.
type Capture struct {
	ctx             context.Context
	cancel          context.CancelFunc
	driver          *divertDriver
	wire            packetWire
	replies         *replyBatch   // owned by readOutput
	singleReply     divertAddress // same reader, for control packets and fragments
	identify        func(Flow, *udpBatch) Flow
	batch           udpBatch          // readNetwork only
	udpEpoch        uint64            // protected by mu, invalidates both UDP snapshots
	udpOwner        func(Flow) uint32 // independent IP Helper scratch space for expiry
	socketOwners    ownerBuffer       // used only by readSockets on an ambiguous UDP event
	decide          Decide
	stack           *userStack
	mu              sync.RWMutex
	maintenance     sync.Mutex
	scratch         []*flowState // reused by maintenance only, cleared after each pass
	flows           map[flowKey]*flowState
	fragments       map[fragmentKey]fragmentState
	outputFragments map[fragmentKey]fragmentState
	udpMark         uint32      // protected by mu
	ownerEvents     [256]uint64 // socket events during attribution, indexed by low port byte
	generation      uint64
	err             error
	stopOnce        sync.Once
	workers         sync.WaitGroup
	done            chan struct{}
}

// Both services are installed under the same Program Files root. Never
// route the release's own upstream connections back into the dev tunnel.
func capturePolicy(dllPath string, decide Decide) Decide {
	if !instance.Dev {
		return decide
	}
	release := filepath.Join(filepath.Dir(filepath.Dir(dllPath)), instance.ReleaseName+" Service", instance.ServiceExe)
	return func(f Flow) Route {
		if strings.EqualFold(f.App, release) {
			return Route{}
		}
		return decide(f)
	}
}

// Start opens the installed WinDivert library from a trusted absolute path.
// Both components are verified before the DLL is loaded.
func Start(ctx context.Context, dllPath string, decide Decide) (*Capture, error) {
	return StartWithTransport(ctx, dllPath, decide, udpport.Plan{})
}

func StartWithTransport(ctx context.Context, dllPath string, decide Decide, plan udpport.Plan) (*Capture, error) {
	if ctx == nil || decide == nil {
		return nil, errors.New("packet capture requires context and routing policy")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	driver, err := loadDivert(dllPath, plan)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	owners := newOwners()
	c := &Capture{ctx: ctx, cancel: cancel, driver: driver, wire: driver, identify: owners.identify, decide: capturePolicy(dllPath, decide),
		udpOwner: new(ownerBuffer).ownerTable,
		flows:    make(map[flowKey]*flowState), fragments: make(map[fragmentKey]fragmentState),
		outputFragments: make(map[fragmentKey]fragmentState), done: make(chan struct{})}
	c.replies = newReplyBatch(driver.injectBatch)
	c.stack, err = openUserStack(ctx, c.lookup, c.deliverPacket, c.finishReplies)
	if err != nil {
		cancel()
		driver.interrupt()
		driver.release()
		return nil, err
	}
	c.stack.finished = c.finish
	c.workers.Add(3)
	go c.readNetwork()
	go c.readSockets(owners)
	go c.expire()
	go func() {
		<-ctx.Done()
		// Interrupt both handles before joining the readers. The DLL must
		// stay loaded until shutdown and the final reply have completed.
		c.stop()
		c.workers.Wait()
		c.stack.close()
		driver.release()
		close(c.done)
	}()
	return c, nil
}

func (c *Capture) stop() {
	c.stopOnce.Do(func() {
		c.cancel() // Every flow is a child of the capture context.
		c.driver.interrupt()
	})
}

func (c *Capture) fail(operation string, err error) {
	if c.ctx.Err() == nil {
		c.mu.Lock()
		if c.err == nil {
			c.err = fmt.Errorf("%s: %w", operation, err)
		}
		c.mu.Unlock()
	}
	c.stop()
}

// StopProfile cancels streams for a profile even when its ID is reused.
func (c *Capture) StopProfile(id string) {
	if id != "" {
		c.updateRoutes(id)
	}
}

// Invalidate rechecks existing flows against the current policy. Unchanged
// routes keep their connections. Call after publishing the new policy.
func (c *Capture) Invalidate() {
	c.updateRoutes("")
}

// Keep the packet reader out of maintenance. The shared lock only
// protects a scan of pointers, with no route compilation or cancellation
// inside it. All mutations of existing routes go through updateRoutes.
func (c *Capture) updateRoutes(stopID string) {
	c.maintenance.Lock()
	defer c.maintenance.Unlock()
	c.mu.Lock()
	c.generation++
	count := len(c.flows)
	c.mu.Unlock()
	if cap(c.scratch) < count {
		c.scratch = make([]*flowState, 0, min(maxFlows, count+count/4+16))
	}
	c.mu.RLock()
	for _, s := range c.flows {
		if !s.closed && (stopID == "" || s.route.Profile == stopID) {
			c.scratch = append(c.scratch, s)
		}
	}
	c.mu.RUnlock()
	for _, s := range c.scratch {
		if stopID == "" && sameRoute(s.route, c.policy(s.flow)) {
			continue
		}
		k := keyFor(s.flow)
		c.mu.Lock()
		if c.flows[k] == s && !s.closed {
			c.removeLocked(k, s)
		}
		c.mu.Unlock()
	}
	clear(c.scratch)
	c.scratch = c.scratch[:0]
}

func sameRoute(a, b Route) bool {
	return a.Block == b.Block && a.Profile == b.Profile && a.Destination == b.Destination
}

func (c *Capture) removeLocked(key flowKey, s *flowState) {
	// A blocked initial SYN never reached a transport. Let its retry use
	// the new policy when a profile finishes starting or recovers.
	if key.network == "udp" || s.route.Block && s.hasSYN && !s.established.Load() {
		c.forgetLocked(key, s)
		return
	}
	s.cancel()
	s.terminated = s.route.Profile != ""
	s.route = Route{Block: true}
	s.closed = true
	s.last.Store(nowNanos())
}

// Called only for the current entry with mu held. The network reader must
// not publish a replacement while gVisor can still deliver to the old UDP
// endpoint. Only close our in-memory endpoint here, never a proxy socket.
func (c *Capture) forgetLocked(key flowKey, s *flowState) {
	s.closed = true
	delete(c.flows, key)
	s.cancel()
	if flow, ok := s.ctx.(*udpFlowContext); ok {
		flow.detach()
	}
}

// Close stops capture and waits for all driver handles to be released.
func (c *Capture) Close() error          { c.stop(); <-c.done; return c.Err() }
func (c *Capture) Done() <-chan struct{} { return c.done }
func (c *Capture) Err() error            { c.mu.RLock(); defer c.mu.RUnlock(); return c.err }

func (c *Capture) lookup(key flowKey) (context.Context, Route, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := c.flows[key]
	if s == nil || s.closed || s.checking || s.ctx.Err() != nil {
		return nil, Route{}, false
	}
	return s.ctx, s.route, true
}

func (c *Capture) finish(key flowKey, ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.flows[key]; s != nil && s.ctx == ctx && !s.closed {
		s.finished = true
		s.last.Store(nowNanos())
	}
}

// Keep the tuple for stray packets, but release the transport immediately.
// In particular, a local reset can arrive before the upstream dial finishes.
func (c *Capture) reset(s *flowState, now int64) {
	c.mu.Lock()
	s.closed = true
	s.last.Store(now)
	c.mu.Unlock()
	s.cancel()
}

func (c *Capture) policy(f Flow) Route {
	if f.PID == uint32(os.Getpid()) {
		return Route{}
	}
	// Without an image, application rules cannot select a safe route.
	// Shared DNS can still use a configured resolver for a known PID.
	if f.PID == 0 || f.App == "" && f.Destination.Port() != 53 {
		return Route{Block: true}
	}
	r := c.decide(f)
	if validateRoute(r) != nil || f.App == "" && r.Profile == "" {
		return Route{Block: true}
	}
	return r
}

func (c *Capture) readSockets(owners *owners) {
	defer c.workers.Done()
	var addr divertAddress
	for {
		if err := c.driver.receiveSocket(&addr); err != nil {
			c.fail("receive socket events", err)
			return
		}
		c.handleSocket(owners, addr)
	}
}

func (c *Capture) handleSocket(owners *owners, addr divertAddress) {
	key, pid := owners.observe(addr)
	if pid == 0 {
		return
	}
	if addr.event() == eventConnect {
		c.retireOtherOwner(key, pid)
		return
	}
	// Only paired UDP closes reach here. The next owner can send without
	// a CONNECT. Invalidate cached decisions, including an in-flight lookup,
	// but don't cancel a relay still sending the socket's last datagram.
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ownerEvents[byte(key.source.Port())]++
	c.udpEpoch++
	s := c.flows[key]
	if s != nil && s.flow.PID == pid && (s.route.Profile == "" || s.route.Block) &&
		s.addr.Timestamp > 0 && s.addr.Timestamp < addr.Timestamp {
		c.forgetLocked(key, s)
	}
}

// The same transport tuple can be reused by an unrelated process before
// its idle timeout. A fresh CONNECT from another PID invalidates only
// that tuple. Do not retain the old owner's route in the new session.
func (c *Capture) retireOtherOwner(key flowKey, pid uint32) {
	c.confirmOwner(key, pid, c.socketOwners.ownerTable)
}

func (c *Capture) confirmOwner(key flowKey, pid uint32, lookup func(Flow) uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ownerEvents[byte(key.source.Port())]++
	if key.network == "udp" {
		c.udpEpoch++
	}
	s := c.flows[key]
	if s == nil {
		return
	}
	// A UDP CONNECT can report System. Suspend just this tuple while
	// IP Helper determines the owner, without holding the capture lock.
	if pid == 4 && key.network == "udp" {
		s.checking = true
		c.mu.Unlock()
		pid = lookup(s.flow)
		c.mu.Lock()
		if c.flows[key] != s {
			return
		}
		s.checking = false
	}
	if pid == 0 || s.flow.PID != pid {
		c.forgetLocked(key, s)
	}
}

func (c *Capture) readNetwork() {
	defer c.workers.Done()
	buf := make([]byte, 65575+(batchSize-1)*1500)
	var addresses [batchSize]divertAddress
	for {
		n, count, err := c.driver.receiveBatch(buf, addresses[:])
		if err != nil {
			c.fail("receive network packets", err)
			return
		}
		if err = c.processBatch(buf[:n], addresses[:count], c.driver.injectBatch); err != nil {
			c.fail("process network batch", err)
			return
		}
		if c.ctx.Err() != nil {
			return
		}
	}
}

// Send each contiguous run of direct packets from the receive buffer. The
// driver consumes both slices synchronously before the buffer is reused.
func (c *Capture) processBatch(data []byte, addresses []divertAddress, send func([]byte, []divertAddress) error) error {
	c.batch = udpBatch{}
	offset, start, first := 0, 0, 0
	for i := range addresses {
		length := wirePacketLength(data[offset:])
		if length == 0 {
			return errPacket
		}
		end := offset + length
		if !c.classifyInBatch(data[offset:end], &addresses[i]) {
			if first < i {
				if err := send(data[start:offset], addresses[first:i]); err != nil {
					return err
				}
			}
			start, first = end, i+1
		}
		offset = end
	}
	if offset != len(data) {
		return errPacket
	}
	if first < len(addresses) {
		return send(data[start:], addresses[first:])
	}
	return nil
}

const batchSize = 32

func wirePacketLength(b []byte) int {
	if len(b) < 20 {
		return 0
	}
	var n int
	switch b[0] >> 4 {
	case 4:
		n = int(binary.BigEndian.Uint16(b[2:4]))
		if n < 20 {
			return 0
		}
	case 6:
		if len(b) < 40 {
			return 0
		}
		n = 40 + int(binary.BigEndian.Uint16(b[4:6]))
	default:
		return 0
	}
	if n > len(b) {
		return 0
	}
	return n
}

// Fragment IDs can be reused before the previous flow expires. The first
// fragment always retires the old decision, even when the new one is dropped.
func (c *Capture) fragment(table map[fragmentKey]fragmentState, p packetInfo, now int64) (fragmentState, bool) {
	id := p.fragmentKey()
	if p.first {
		c.mu.Lock()
		delete(table, id)
		c.mu.Unlock()
		return fragmentState{}, true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	f := table[id]
	return f, f.flow != nil && c.flows[f.key] == f.flow && !f.flow.closed && !f.flow.checking && now-f.at <= int64(fragmentLifetime)
}

func (c *Capture) rememberFragment(table map[fragmentKey]fragmentState, id fragmentKey, f fragmentState) {
	c.mu.Lock()
	if c.flows[f.key] == f.flow && !f.flow.closed && len(table) < maxFlows {
		table[id] = f
	}
	c.mu.Unlock()
}

// classifyInBatch returns true only for packets to be reinjected unchanged.
func (c *Capture) classifyInBatch(b []byte, addr *divertAddress) bool {
	p, err := parsePacket(b)
	now := nowNanos()
	var key flowKey
	var s *flowState
	if p.fragment {
		frag, ok := c.fragment(c.fragments, p, now)
		if !ok {
			return false
		}
		key, s = frag.key, frag.flow
	}
	// A malformed transport header can still identify a new datagram.
	if err != nil {
		return false
	}
	var reopen, cached, blocked, closed, tunneled bool
	udpDatagram := p.protocol == 17 && p.first
	var events uint64
	if p.first {
		key = keyFor(p.flow)
		c.mu.RLock()
		s = c.flows[key]
		// A retransmitted SYN has the same initial sequence number. A new
		// connection may reuse the tuple while the old entry is still cached.
		reopen = s != nil && p.protocol == 6 && p.tcpFlags&0x12 == 0x02 &&
			(!s.hasSYN || s.initialSeq != p.tcpSequence)
		// TCP cache hits need only one synchronized snapshot. UDP can
		// block on owner lookup and must re-read the decision afterwards.
		if s != nil && !reopen && !udpDatagram {
			cached = true
			blocked, closed, tunneled = s.route.Block, s.closed || s.checking, s.route.Profile != ""
		} else {
			events = c.ownerEvents[byte(key.source.Port())]
			if udpDatagram && c.batch.epoch != c.udpEpoch {
				c.batch = udpBatch{epoch: c.udpEpoch}
			}
		}
		c.mu.RUnlock()
	}
	// Unconnected UDP sockets can reuse a port without any socket event.
	// Only the first fragment carries ports for the ownership check.
	f := p.flow
	if udpDatagram {
		f = c.identify(f, &c.batch)
		reopen = s != nil && (s.flow.PID != f.PID || s.flow.App != f.App)
	}
	if reopen {
		c.mu.Lock()
		if c.flows[key] == s {
			c.forgetLocked(key, s)
		}
		c.mu.Unlock()
		s = nil
	}
	if s == nil {
		if !udpDatagram {
			f = c.identify(f, nil)
		}
		for {
			c.mu.RLock()
			gen := c.generation
			c.mu.RUnlock()
			r := c.policy(f)
			if r.Block && f.App == "" {
				// Retry attribution on the next packet, including a TCP SYN retry.
				return false
			}
			if r.Profile != "" && p.protocol == 6 && p.tcpFlags&0x12 != 0x02 {
				r = Route{Block: true}
			}
			c.mu.Lock()
			// A socket event can race identification and policy evaluation
			// before there is an entry for the socket reader to retire. A
			// collision in this small table only causes a fresh lookup.
			if current := c.ownerEvents[byte(key.source.Port())]; events != current {
				c.mu.Unlock()
				events = current
				next := c.identify(p.flow, nil)
				// Do not forward the previous socket's packet with a new
				// owner's permissions. The next packet starts a fresh lookup.
				if next.PID != f.PID || next.App != f.App {
					return false
				}
				continue
			}
			if gen != c.generation {
				c.mu.Unlock()
				continue
			}
			if existing := c.flows[key]; existing != nil {
				s = existing
				c.mu.Unlock()
				break
			}
			if len(c.flows) >= maxFlows {
				c.mu.Unlock()
				return false
			}
			ctx, cancel := context.WithCancel(c.ctx)
			if f.Network == "udp" && !r.Block && r.Profile != "" {
				// Reserve zero for unmarked packets. Marks are checked within
				// a tuple, so a collision on wrap would require an old reply
				// to survive billions of new flows in the bounded output queue.
				c.udpMark++
				if c.udpMark == 0 {
					c.udpMark++
				}
				ctx = &udpFlowContext{Context: ctx, mark: c.udpMark}
			}
			s = &flowState{flow: f, route: r, ctx: ctx, cancel: cancel, addr: *addr, created: now,
				hasSYN: p.protocol == 6 && p.tcpFlags&0x12 == 0x02, initialSeq: p.tcpSequence}
			if s.hasSYN {
				s.synData = uint16(p.payload)
				if p.fragment {
					// The first fragment does not give the total TCP payload.
					s.synData = 65535
				}
			}
			s.last.Store(now)
			s.iface.Store(binary.LittleEndian.Uint64(addr.Data[:8]))
			c.flows[key] = s
			c.mu.Unlock()
			break
		}
	}
	if !cached {
		c.mu.RLock()
		blocked, closed, tunneled = s.route.Block, s.closed || s.checking, s.route.Profile != ""
		c.mu.RUnlock()
	}
	touch(&s.last, now)
	iface := binary.LittleEndian.Uint64(addr.Data[:8])
	if iface != s.iface.Load() {
		s.iface.Store(iface)
	}
	if p.protocol == 6 {
		if p.tcpFlags&0x16 == 0x10 && !s.established.Load() && !closed && !blocked {
			// Only the client can confirm that a tunneled SYN-ACK reached
			// it. Direct return packets never go through this stack.
			if !tunneled {
				s.established.Store(true)
			} else if ack := s.synAck.Load(); ack != 0 && p.tcpAck == uint32(ack) && s.matchesSYN(p.tcpSequence) {
				s.established.Store(true)
			}
		}
		if !closed && p.tcpFlags&0x04 != 0 {
			c.reset(s, now)
		}
	}
	if p.fragment && p.first && !closed && !blocked {
		c.rememberFragment(c.fragments, p.fragmentKey(), fragmentState{key, s, *addr, now})
	}
	if blocked || closed {
		return false
	}
	if !tunneled {
		return true
	}
	offload := p.localOffload(b, addr)
	if !offload && !p.fragment && !c.wire.fixChecksums(b, addr) {
		return false
	}
	c.stack.injectPacket(b, p.version, offload)
	return false
}

// deliver writes the reverse packet to the original Windows interface.
func (c *Capture) deliver(b []byte) {
	c.deliverReply(b, 0, nil)
}

func (c *Capture) deliverReply(b []byte, checksummed byte, mark *uint32) {
	p, err := parsePacket(b)
	key := flowKey{p.flow.Network, p.flow.Destination, p.flow.Source}
	var group *flowState
	// Acknowledgements for an upload can be just as frequent as data on
	// a download. Keep SYN, FIN and RST as ordering barriers.
	tcpBatch := p.protocol == 6 && (p.tcpFlags == 0x10 || p.payload > 0 && p.tcpFlags&0x07 == 0)
	udpBatch := p.protocol == 17 && p.payload > 0
	canGroup := c.replies != nil && err == nil && (tcpBatch || udpBatch) && p.first &&
		!p.fragment && len(b) <= maxReplyBytes && wirePacketLength(b) == len(b)
	var before *flowState
	var flushed bool
	if q := c.replies; q != nil {
		// Send earlier data before a reset can close its flow. The send
		// may block long enough for another process to reuse the tuple.
		if len(q.addrs) != 0 && (!canGroup || len(q.data)+len(b) > maxReplyBytes) {
			if p.first {
				c.mu.RLock()
				before = c.flows[key]
				c.mu.RUnlock()
				flushed = true
			}
			c.finishReplies(false)
		}
		if c.ctx.Err() != nil {
			q.release()
			return
		}
	}
	now := nowNanos()
	var addr divertAddress
	var s *flowState
	var valid bool
	if err == nil && p.first {
		c.mu.RLock()
		s = c.flows[key]
		valid = s != nil && !s.checking && ((!s.route.Block && s.route.Profile != "" && !s.closed) ||
			(s.terminated && p.protocol == 6 && p.payload == 0 && p.tcpFlags&0x05 != 0))
		c.mu.RUnlock()
		// A UDP reply can already be stale when readOutput dequeues it.
		// Reject it before it can retire a new owner's matching fragment ID.
		if p.protocol == 17 && mark != nil && (s == nil || *mark != udpReplyMark(s.ctx)) {
			return
		}
	}
	if p.fragment {
		frag, ok := c.fragment(c.outputFragments, p, now)
		// IPv6 fragment IDs are shared across transports. A stale UDP
		// tail must not attach to an unmarked TCP datagram either.
		if !ok || !p.first && mark != nil && *mark != udpReplyMark(frag.flow.ctx) {
			return
		}
		addr = frag.addr
	}
	if err != nil {
		return
	}
	if p.first {
		if !valid || flushed && before != s {
			return
		}
		if canGroup {
			group = s
		}
		addr = s.address()
		if p.protocol == 6 {
			// A previous dial can leave a reset in the stack's output queue
			// after Windows has reused the tuple. Until the handshake is
			// confirmed, only accept replies acknowledging the current SYN.
			if p.tcpFlags&0x06 != 0 && s.hasSYN && !s.established.Load() &&
				(p.tcpFlags&0x10 == 0 || !s.matchesSYN(p.tcpAck)) {
				return
			}
			if p.tcpFlags&0x06 == 0 && s.hasSYN && !s.established.Load() && s.synAck.Load() == 0 {
				// The new endpoint cannot have sent data before its SYN-ACK.
				return
			}
			touch(&s.last, now)
			if p.tcpFlags&0x02 != 0 && p.tcpFlags&0x10 != 0 {
				s.synAck.Store(uint64(p.tcpSequence) + 1)
			}
			if p.tcpFlags&0x04 != 0 {
				c.reset(s, now)
			}
		} else {
			touch(&s.udpReply, now)
		}
		if p.fragment {
			c.rememberFragment(c.outputFragments, p.fragmentKey(), fragmentState{key, s, addr, now})
		}
	}
	if group != nil {
		checksums := c.wire
		if p.canReuseChecksum(b, checksummed) {
			addr.markChecksums(p.version, p.protocol)
			checksums = nil
		}
		q := c.replies
		q.add(b, addr.inbound(), group, checksums)
		if len(q.addrs) == maxRepliesPerBatch {
			c.finishReplies(false)
		}
		return
	}
	c.singleReply = addr.inbound()
	c.injectReply(b, &c.singleReply, p.fragment)
}

func (c *Capture) injectReply(b []byte, addr *divertAddress, fragment bool) {
	if !fragment && !c.wire.fixChecksums(b, addr) {
		return
	}
	if c.ctx.Err() != nil {
		return
	}
	if err := c.wire.inject(b, addr); err != nil {
		c.fail("inject returned packet", err)
	}
}

func (c *Capture) expire() {
	defer c.workers.Done()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.expireAt(nowNanos())
		}
	}
}

func (s *flowState) expired(now int64) bool {
	age := now - s.last.Load()
	if (s.closed || s.finished) && age > int64(fragmentLifetime) {
		return true
	}
	if s.flow.Network == "udp" {
		return age > int64(udpIdle)
	}
	// Established tunneled TCP must survive arbitrary idle periods.
	return !s.established.Load() && now-s.created > int64(time.Minute) ||
		s.route.Profile == "" && age > int64(10*time.Minute)
}

func (c *Capture) expireAt(now int64) {
	c.maintenance.Lock()
	defer c.maintenance.Unlock()
	c.mu.RLock()
	for _, s := range c.flows {
		if s.expired(now) {
			c.scratch = append(c.scratch, s)
		}
	}
	fragments := len(c.fragments)+len(c.outputFragments) > 0
	c.mu.RUnlock()
	for _, s := range c.scratch {
		key := keyFor(s.flow)
		// Replies alone must not keep an abandoned relay alive. For a
		// receive-only stream, verify the local socket outside the flow lock.
		// This also covers UDP sockets that never produced a CONNECT event.
		if key.network == "udp" && c.udpOwner != nil {
			last, reply := s.last.Load(), s.udpReply.Load()
			if now-last > int64(udpIdle) && reply > last && now-reply <= int64(udpIdle) &&
				s.flow.PID != 0 && c.udpOwner(s.flow) == s.flow.PID {
				s.last.CompareAndSwap(last, reply)
			}
		}
		c.mu.Lock()
		drop := c.flows[key] == s && s.expired(now)
		if drop {
			c.forgetLocked(key, s)
		}
		c.mu.Unlock()
	}
	clear(c.scratch)
	c.scratch = c.scratch[:0]
	if !fragments {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, table := range []map[fragmentKey]fragmentState{c.fragments, c.outputFragments} {
		for k, f := range table {
			if now-f.at > int64(fragmentLifetime) {
				delete(table, k)
			}
		}
	}
}
