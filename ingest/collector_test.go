package ingest

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	telemetryv1 "github.com/arush-sal/gt7-telemetry-collector/gen/gt7/telemetry/v1"
)

// fakePub records published frames so tests can assert on them without gRPC.
type fakePub struct{ frames []*telemetryv1.TelemetryFrame }

func (f *fakePub) Publish(fr *telemetryv1.TelemetryFrame) { f.frames = append(f.frames, fr) }

// readFix loads an encrypted packet fixture from the protocol package's testdata.
func readFix(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "protocol", "testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

// TestPipelineHappyPath feeds the eight real fixtures through the pipeline and asserts each decodes,
// maps, and publishes in order with a monotonic sequence. The fixtures are sampled far apart in the
// capture, so every packet after the first is legitimately preceded by a PackageID gap.
func TestPipelineHappyPath(t *testing.T) {
	pub := &fakePub{}
	p := NewPipeline(nil, pub)

	// Glob all packet_*.bin and filter out the format-C prefix explicitly, rather than relying on
	// a numeric-suffix pattern that would silently under-count a mis-named format-A fixture (e.g.
	// packet_8.bin).
	allFixtures, err := filepath.Glob(filepath.Join("..", "protocol", "testdata", "packet_*.bin"))
	if err != nil {
		t.Fatalf("glob fixtures: %v", err)
	}
	var fixtures []string
	for _, f := range allFixtures {
		if !strings.HasPrefix(filepath.Base(f), "packet_c_") {
			fixtures = append(fixtures, f)
		}
	}
	if len(fixtures) != 8 {
		t.Fatalf("want 8 fixtures, got %d", len(fixtures))
	}
	for i, f := range fixtures {
		p.Handle(readFix(t, filepath.Base(f)), time.Unix(int64(i), 0))
	}

	c := p.Counters()
	if c.Published != 8 || len(pub.frames) != 8 {
		t.Fatalf("published %d frames (counter %d), want 8", len(pub.frames), c.Published)
	}
	if c.Valid != 8 {
		t.Errorf("Valid = %d, want 8", c.Valid)
	}
	if c.Foreign != 0 || c.Short != 0 || c.Stale != 0 || c.Resets != 0 {
		t.Errorf("unexpected drops: %+v", c)
	}
	if c.Gaps != 7 {
		t.Errorf("Gaps = %d, want 7 (fixtures sampled far apart)", c.Gaps)
	}
	// First frame: cross-verified identity, sequence 1, no gap (cold start).
	if f0 := pub.frames[0]; f0.CarId != 1984 || f0.Sequence != 1 || f0.Gap {
		t.Errorf("frame0 = {car %d seq %d gap %v}, want {1984 1 false}", f0.CarId, f0.Sequence, f0.Gap)
	}
	if pub.frames[1].Gap != true {
		t.Error("frame1 should be flagged as a gap")
	}
}

// TestPipelineFormatC feeds the eight format-C fixtures (368-byte packets) through the pipeline.
// Decrypt and Decode both operate on the shared 0x128-byte region common to formats A and C, so
// the full decrypt -> decode -> map -> publish path should handle C identically to A now that C is
// the collector's default wire format (see heartbeat.go). Like the format-A happy path, these
// fixtures are sampled far apart with a monotonically increasing PackageID, so all 8 should publish.
func TestPipelineFormatC(t *testing.T) {
	pub := &fakePub{}
	p := NewPipeline(nil, pub)

	fixtures, err := filepath.Glob(filepath.Join("..", "protocol", "testdata", "packet_c_*.bin"))
	if err != nil {
		t.Fatalf("glob format-C fixtures: %v", err)
	}
	if len(fixtures) != 8 {
		t.Fatalf("want 8 format-C fixtures, got %d", len(fixtures))
	}
	for i, f := range fixtures {
		p.Handle(readFix(t, filepath.Base(f)), time.Unix(int64(i), 0))
	}

	c := p.Counters()
	if c.Published != 8 || len(pub.frames) != 8 {
		t.Fatalf("published %d frames (counter %d), want 8", len(pub.frames), c.Published)
	}
}

// TestPipelineDropsDuplicate feeds the same packet twice; the second is a duplicate and must be
// dropped as stale, not published.
func TestPipelineDropsDuplicate(t *testing.T) {
	pub := &fakePub{}
	p := NewPipeline(nil, pub)

	pkt := readFix(t, "packet_00.bin")
	p.Handle(pkt, time.Unix(0, 0))
	p.Handle(pkt, time.Unix(1, 0))

	c := p.Counters()
	if c.Published != 1 || len(pub.frames) != 1 {
		t.Errorf("published %d, want 1", len(pub.frames))
	}
	if c.Stale != 1 {
		t.Errorf("Stale = %d, want 1", c.Stale)
	}
	if c.Valid != 2 { // both decrypted OK; the duplicate is valid but dropped by dedup
		t.Errorf("Valid = %d, want 2", c.Valid)
	}
}

// TestPipelineDropsForeign feeds bytes that are not a valid GT7 packet; decryption fails the magic
// check, so the packet is counted foreign and nothing is published.
func TestPipelineDropsForeign(t *testing.T) {
	pub := &fakePub{}
	p := NewPipeline(nil, pub)

	p.Handle(make([]byte, 296), time.Unix(0, 0)) // correct length, all zeros -> wrong magic

	c := p.Counters()
	if c.Foreign != 1 || c.Short != 0 {
		t.Errorf("Foreign=%d Short=%d, want Foreign=1 Short=0", c.Foreign, c.Short)
	}
	if c.Valid != 0 {
		t.Errorf("Valid = %d, want 0 (foreign packet)", c.Valid)
	}
	if len(pub.frames) != 0 {
		t.Errorf("published %d frames, want 0", len(pub.frames))
	}
}

// TestPipelineDropsShort feeds a wrong-length datagram; it must be counted Short (not Foreign),
// since the failure is a length problem, not a foreign packet.
func TestPipelineDropsShort(t *testing.T) {
	pub := &fakePub{}
	p := NewPipeline(nil, pub)

	p.Handle(make([]byte, 100), time.Unix(0, 0)) // too short -> ErrPacketLength

	c := p.Counters()
	if c.Short != 1 || c.Foreign != 0 {
		t.Errorf("Short=%d Foreign=%d, want Short=1 Foreign=0", c.Short, c.Foreign)
	}
	if len(pub.frames) != 0 {
		t.Errorf("published %d frames, want 0", len(pub.frames))
	}
}

// firstFrameSource feeds one fixture through p and returns the published frame's Source.
func firstFrameSource(t *testing.T, p *Pipeline, pub *fakePub) telemetryv1.Source {
	t.Helper()
	p.Handle(readFix(t, "packet_00.bin"), time.Unix(0, 0))
	if len(pub.frames) != 1 {
		t.Fatalf("published %d frames, want 1", len(pub.frames))
	}
	return pub.frames[0].Source
}

func TestPipelineDefaultSourceLive(t *testing.T) {
	pub := &fakePub{}
	if got := firstFrameSource(t, NewPipeline(nil, pub), pub); got != telemetryv1.Source_SOURCE_LIVE {
		t.Fatalf("source %v, want SOURCE_LIVE", got)
	}
}

func TestPipelineWithSourceReplay(t *testing.T) {
	pub := &fakePub{}
	p := NewPipeline(nil, pub, WithSource(telemetryv1.Source_SOURCE_REPLAY))
	if got := firstFrameSource(t, p, pub); got != telemetryv1.Source_SOURCE_REPLAY {
		t.Fatalf("source %v, want SOURCE_REPLAY", got)
	}
}

// TestPipelineSteeringWheelAngle checks that every published frame carries the angle: a reading on
// format C, unset (not 0) on format A, which does not have the fields.
func TestPipelineSteeringWheelAngle(t *testing.T) {
	pub := &fakePub{}
	p := NewPipeline(nil, pub)
	p.Handle(readFix(t, "packet_c_00.bin"), time.Unix(0, 0))
	p.Handle(readFix(t, "packet_00.bin"), time.Unix(1, 0))
	if len(pub.frames) != 2 {
		t.Fatalf("published %d frames, want 2", len(pub.frames))
	}
	c, a := pub.frames[0], pub.frames[1]
	if c.SteeringWheelAngleDeg == nil {
		t.Fatal("format C: no steering wheel angle")
	}
	want := float64(c.WheelRotation) * 180 / math.Pi
	if got := float64(*c.SteeringWheelAngleDeg); math.Abs(got-want) > 1e-4 || got >= 0 {
		t.Errorf("format C: angle %v, want %v (turning right, negative)", got, want)
	}
	if a.SteeringWheelAngleDeg != nil {
		t.Errorf("format A: angle %v, want unset", *a.SteeringWheelAngleDeg)
	}
}
