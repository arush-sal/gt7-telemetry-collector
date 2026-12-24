package telemetry

import (
	"math"
	"testing"

	"github.com/arush-sal/gt7-telemetry-collector/protocol"
)

// steerFrame builds a decoded format-C frame from degrees, the unit the recorded values below are in.
func steerFrame(car int32, wheel, frontLeft, frontRight float64) protocol.GT7DData {
	rad := func(deg float64) float32 { return float32(deg * math.Pi / 180) }
	return protocol.GT7DData{
		CarID:              car,
		WheelBase:          2.9,
		WheelRotation:      rad(wheel),
		WheelSteeringAngle: [2]float32{rad(frontLeft), rad(frontRight)},
	}
}

func with(d protocol.GT7DData, change func(*protocol.GT7DData)) protocol.GT7DData {
	change(&d)
	return d
}

const null = math.MaxFloat64 // "no reading" in the want column

func checkAngles(t *testing.T, tol float64, steps []angleStep) {
	t.Helper()
	var s SteeringWheel
	for i, st := range steps {
		got := s.Angle(st.in)
		switch {
		case st.want == null && got != nil:
			t.Errorf("step %d: got %v, want no reading", i, *got)
		case st.want != null && got == nil:
			t.Errorf("step %d: got no reading, want %v", i, st.want)
		case got != nil && !(math.Abs(float64(*got)-st.want) <= tol): // written so that NaN fails
			t.Errorf("step %d: got %v, want %v +/- %v", i, *got, st.want, tol)
		}
	}
}

type angleStep struct {
	in   protocol.GT7DData
	want float64
}

// Up to 170 deg the value is GT7's own reading, whatever the front wheels say.
func TestSteeringWheelDirect(t *testing.T) {
	checkAngles(t, 0.001, []angleStep{
		{steerFrame(2108, 0, 0.03, -0.03), 0},
		{steerFrame(2108, 92.2, 7.4, 5.1), 92.2},
		{steerFrame(2108, -169.8486, -9.22309, -13.77093), -169.8486},
	})
}

// Recorded turns to full lock (2026-12-25, one wheel): wheel_rotation stops at 180 deg while the
// front wheels keep turning. Full lock is 450 deg in both cars although their ratios differ.
func TestSteeringWheelPastItsStop(t *testing.T) {
	checkAngles(t, 2, []angleStep{
		{steerFrame(2108, 169.9585, 13.77682, 9.24001), 169.9585},
		{steerFrame(2108, 171.4416, 13.89694, 9.32073), 171.4416},
		{steerFrame(2108, 179.4617, 14.54643, 9.75722), 179.4617},
		{steerFrame(2108, 180, 26.85191, 18.02534), 331.3},
		{steerFrame(2108, 180, 36.45725, 24.47850), 450},
	})
	checkAngles(t, 2, []angleStep{
		{steerFrame(1537, 163.0855, 10.98344, 7.60858), 163.0855},
		{steerFrame(1537, 180, 30.15717, 20.99730), 450},
	})
	// Some sources go past 180 on their own; the estimate must agree with them.
	checkAngles(t, 2, []angleStep{
		{steerFrame(396, 166.9287, 13.55732, 9.17400), 166.9287},
		{steerFrame(396, 241.8258, 19.68416, 13.30926), 241.8258},
	})
}

// Anything that is not a reading is nil, never 0.
func TestSteeringWheelNoReading(t *testing.T) {
	lock := steerFrame(2108, 180, 36.45725, 24.47850)
	turn := steerFrame(2108, 169.9585, 13.77682, 9.24001)
	straight := steerFrame(2108, 0, 0, 0)
	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	checkAngles(t, 2, []angleStep{
		{lock, null}, // ratio not known yet
		{turn, 170},
		{lock, 450},
		{steerFrame(1537, 180, 30.15717, 20.99730), null}, // other car: ratio forgotten
		{turn, 170},
		{with(turn, func(d *protocol.GT7DData) { d.IsLoading = true }), null},
		{lock, null}, // loading forgets it too
		{turn, 170},
		{steerFrame(0, 0, 0, 0), null}, // no car
		{lock, null},
		{turn, 170},
		{protocol.GT7DData{CarID: 2108}, null}, // packet format without the tail
		{with(turn, func(d *protocol.GT7DData) { d.WheelRotation = nan }), null},
		{turn, 170},
		{with(straight, func(d *protocol.GT7DData) { d.WheelRotation = inf }), null},
		{with(straight, func(d *protocol.GT7DData) { d.WheelRotation = -inf }), null},
		{with(lock, func(d *protocol.GT7DData) { d.WheelSteeringAngle[0] = nan }), null},
		{with(lock, func(d *protocol.GT7DData) { d.WheelSteeringAngle[0] = 3 }), null}, // over MaxSteeringWheelAngle
		{lock, 450}, // bad frames did not disturb the ratio
	})
}

// Recorded after a load: wheel_rotation returns from its old value at 30 deg per frame while the
// front wheels are already straight. Those frames must not become the ratio.
func TestSteeringWheelIgnoresReturnAfterLoading(t *testing.T) {
	checkAngles(t, 0.001, []angleStep{
		{with(steerFrame(2108, -141.0271, 0.01002, -0.00999), func(d *protocol.GT7DData) { d.IsLoading = true }), null},
		{steerFrame(2108, -110.9971, 0.00891, -0.02259), -110.9971},
		{steerFrame(2108, -180, -24.47850, -36.45725), null},
	})
}

// The ratio follows the latest turn: the same car id can have a different one (car 396: 11.0 and 14.6).
func TestSteeringWheelRatioFollowsLatestTurn(t *testing.T) {
	checkAngles(t, 0.1, []angleStep{
		{steerFrame(396, 165, 15, 15), 165},
		{steerFrame(396, 180, 20, 20), 220},
		{steerFrame(396, 146, 10, 10), 146},
		{steerFrame(396, 180, 20, 20), 292},
	})
}

// 1000 deg/s (16.7 deg per frame at 60 Hz) from centre to full lock right after a car change: the
// ratio must be learned on the way through, with no missing reading.
func TestSteeringWheelFastTurnAfterCarChange(t *testing.T) {
	const ratio = 14.768
	steps := []angleStep{{steerFrame(1537, 0, 0, 0), 0}}
	for a := 0.0; a <= 450; a += 1000.0 / 60 {
		steps = append(steps, angleStep{steerFrame(2108, min(a, 180), a/ratio, a/ratio), a})
	}
	checkAngles(t, 0.01, steps)
}

// A load in the middle of a turn: no reading while loading, no ratio from the frames after it, and
// the next turn is right.
func TestSteeringWheelLoadingMidTurn(t *testing.T) {
	loading := func(d *protocol.GT7DData) { d.IsLoading = true }
	checkAngles(t, 2, []angleStep{
		{steerFrame(2108, 169.9585, 13.77682, 9.24001), 169.9585},
		{steerFrame(2108, 180, 26.85191, 18.02534), 331.3},
		{with(steerFrame(2108, 150, 0.01, -0.01), loading), null},
		{steerFrame(2108, 120, 0.02, -0.01), 120},
		{steerFrame(2108, 180, 26.85191, 18.02534), null},
		{steerFrame(2108, 169.9585, 13.77682, 9.24001), 169.9585},
		{steerFrame(2108, 180, 26.85191, 18.02534), 331.3},
	})
}
