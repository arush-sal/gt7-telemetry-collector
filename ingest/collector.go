package ingest

import (
	"errors"
	"sync/atomic"
	"time"

	telemetryv1 "github.com/arush-sal/gt7-telemetry-collector/gen/gt7/telemetry/v1"
	"github.com/arush-sal/gt7-telemetry-collector/protocol"
	"github.com/arush-sal/gt7-telemetry-collector/rawsink"
	"github.com/arush-sal/gt7-telemetry-collector/telemetry"
)

// Publisher is the subset of the transport publisher the pipeline needs. Depending on this
// interface (rather than the concrete gRPC type) keeps ingest decoupled from transport and lets
// tests substitute a fake.
type Publisher interface {
	Publish(f *telemetryv1.TelemetryFrame)
}

// Pipeline runs one received packet through the full decode path and publishes the resulting
// canonical frame. Handle is meant to run inline on the single receive goroutine; the blocking
// stages (raw dump, publish) are non-blocking behind their own buffers. All drops are counted, not
// returned — the receive path must never stall or branch on per-packet errors.
type Pipeline struct {
	raw   rawsink.RawSink   // optional debug dump; nil when disabled
	dedup *protocol.Deduper // persistent dedup state
	pub   Publisher

	steering telemetry.SteeringWheel // learns the car's steering ratio; receive goroutine only

	source telemetryv1.Source // stamped on every frame; set at construction, read-only after

	seq     atomic.Uint64 // frames published (also the frame sequence number)
	valid   atomic.Uint64 // valid GT7 packets (decrypted with correct magic), before dedup
	foreign atomic.Uint64 // wrong-magic packets (foreign/corrupt, not a GT7 packet)
	short   atomic.Uint64 // wrong-length packets (truncated or unexpected size)
	stale   atomic.Uint64 // duplicates / small reorders dropped by dedup
	resets  atomic.Uint64 // session-reset packets accepted
	gaps    atomic.Uint64 // accepted packets preceded by a PackageID gap
}

// Counters is a snapshot of the pipeline's packet accounting.
type Counters struct {
	Published uint64
	Valid     uint64
	Foreign   uint64
	Short     uint64
	Stale     uint64
	Resets    uint64
	Gaps      uint64
}

// Option configures a Pipeline at construction.
type Option func(*Pipeline)

// WithSource sets the Source stamped on every frame (default SOURCE_LIVE). Use SOURCE_REPLAY when
// feeding replay.Source.Play into Handle.
func WithSource(s telemetryv1.Source) Option {
	return func(p *Pipeline) { p.source = s }
}

// NewPipeline builds a pipeline that publishes to pub and, if raw is non-nil, tees each raw
// (still-encrypted) packet to it for debugging.
func NewPipeline(raw rawsink.RawSink, pub Publisher, opts ...Option) *Pipeline {
	dd := protocol.NewDeduper()
	p := &Pipeline{raw: raw, dedup: &dd, pub: pub, source: telemetryv1.Source_SOURCE_LIVE}
	for _, o := range opts {
		o(p)
	}
	return p
}

// Handle processes one received packet: tee raw -> decrypt -> dedup -> decode -> map -> publish.
// It never blocks and never returns an error; every rejection increments a counter.
func (p *Pipeline) Handle(payload []byte, recvTS time.Time) {
	if p.raw != nil {
		_ = p.raw.Write(recvTS, payload) // encrypted bytes, buffered; errors counted inside the sink
	}

	dec, err := protocol.Decrypt(payload)
	if err != nil {
		// A wrong-length datagram is malformed/truncated (Short); anything else is a foreign or
		// corrupt packet whose magic did not match (Foreign). Decrypt guarantees an exact-length
		// packet on success, so PeekPackageID and Decode below are safe without a separate Validate.
		if errors.Is(err, protocol.ErrPacketLength) {
			p.short.Add(1)
		} else {
			p.foreign.Add(1)
		}
		return
	}
	p.valid.Add(1) // a genuine GT7 packet (correct magic/length), regardless of dedup outcome

	id := protocol.PeekPackageID(dec) // peek before decoding (skip decode on stale packets)
	gap := p.dedup.Gap(id)
	accept, reset := p.dedup.Accept(id)
	if !accept {
		p.stale.Add(1)
		return
	}
	if reset {
		gap = false
		p.resets.Add(1)
	}
	if gap {
		p.gaps.Add(1)
	}

	d, err := protocol.Decode(dec)
	if err != nil {
		// Should not happen after Validate, but guard rather than publish garbage.
		p.short.Add(1)
		return
	}

	seq := p.seq.Add(1)
	frame := telemetry.ToCanonical(d, telemetry.CaptureMeta{
		RecvTime: recvTS,
		Sequence: seq,
		Gap:      gap,
		Source:   p.source,
	})
	frame.SteeringWheelAngleDeg = p.steering.Angle(d)
	p.pub.Publish(frame)
}

// Counters returns a snapshot of the pipeline's packet accounting.
func (p *Pipeline) Counters() Counters {
	return Counters{
		Published: p.seq.Load(),
		Valid:     p.valid.Load(),
		Foreign:   p.foreign.Load(),
		Short:     p.short.Load(),
		Stale:     p.stale.Load(),
		Resets:    p.resets.Load(),
		Gaps:      p.gaps.Load(),
	}
}
