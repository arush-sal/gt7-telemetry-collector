package telemetry

import (
	"math"

	"github.com/arush-sal/gt7-telemetry-collector/protocol"
)

// MaxSteeringWheelAngle bounds TelemetryFrame.steering_wheel_angle_deg in both directions. It only
// catches broken values: at full lock the estimate is about 450 deg in every car that reached it.
const MaxSteeringWheelAngle = 900

const (
	// GT7 usually stops wheel_rotation at 180 deg (176 deg in one car), so it is used as it is only
	// below both, and the front wheels take over above.
	directMax = 170.0
	// The steering ratio is learned from here up to directMax. It is noisy at small angles.
	learnMin = 90.0
	// Measured ratios are 11 to 18. After a load, wheel_rotation takes a few frames to return from
	// its old value while the front wheels are already straight, which gives ratios in the thousands.
	maxRatio = 45.0
)

// SteeringWheel turns decoded frames into the angle of GT7's in-game steering wheel. It needs every
// frame of one stream in order, because the steering ratio is learned as the car is driven. The zero
// value is ready to use; it is not safe for concurrent use.
//
// The angle equals the driver's hands with a steering wheel, not with a controller. The evidence and
// limits are in docs/adr/0004-steering-wheel-angle.md.
type SteeringWheel struct {
	carID int32
	ratio float64 // steering wheel degrees per front-wheel degree; 0 = not known yet
}

// Angle returns the in-game steering wheel angle of d in degrees (0 = centred, + = left), or nil when
// there is no reading: while loading, with no car, on a packet format without the fields, or past
// 170 deg before the ratio is known.
func (s *SteeringWheel) Angle(d protocol.GT7DData) *float32 {
	// The wheelbase is in the same part of the packet as the steering fields and is never 0 for a
	// loaded car, so 0 means the packet format does not carry them.
	noReading := d.CarID == 0 || d.IsLoading || d.WheelBase == 0
	if noReading || d.CarID != s.carID {
		*s = SteeringWheel{carID: d.CarID}
	}
	if noReading {
		return nil
	}

	const degrees = 180 / math.Pi
	angle := float64(d.WheelRotation) * degrees
	front := float64(d.WheelSteeringAngle[0]+d.WheelSteeringAngle[1]) / 2 * degrees
	if math.IsInf(angle, 0) {
		return nil
	}
	if size := math.Abs(angle); size > directMax {
		if s.ratio == 0 {
			return nil
		}
		angle = front * s.ratio
	} else if r := angle / front; size >= learnMin && r > 0 && r < maxRatio {
		// The latest value, not an average: it has no step at directMax and follows a changed setup.
		s.ratio = r
	}
	if !(math.Abs(angle) <= MaxSteeringWheelAngle) { // also true for NaN
		return nil
	}
	v := float32(angle)
	return &v
}
