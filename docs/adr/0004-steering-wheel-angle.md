# ADR 0004: Steering is the angle of GT7's in-game steering wheel

- Status: Accepted
- Date: 2026-12-25
- Requirements: C-030
- Changes: ADR 0002, rule 1 ("No fabricated steering"), which made steering
  unavailable because no field was a verified driver input

## Context

ADR 0002 sent `inputs.steering` as `null` until a field was verified, and asked
for unit, range, neutral point and provenance when one was. On 2026-12-25 the
packets were recorded while a driver held known angles on a steering wheel.
The wheel base turns 540 deg to each side (counted by hand) with its sensitivity
(SEN) on AUTO. The recording is not in this repository.

## Decision

1. The canonical frame gets one new field, `steering_wheel_angle_deg`
   (`optional float`, 108): degrees, 0 = centred, + = left. Existing fields keep
   their meaning and `SchemaVersion` stays 1.
2. `gt7.inputs.v1` sends the same number as `inputs.steering` and describes it
   in `capabilities.steering`. This is the additive capability that ADR 0002
   rule 6 allows, so the protocol stays v1.
3. No reading is unset (`null` in the browser stream), never `0`: while loading,
   with no car, on packet formats without the fields, and past 170 deg before
   the steering ratio is known.

### What the value is

The angle of GT7's **in-game** steering wheel.

- With a steering wheel it follows the driver's hands.
- With a controller it does **not** follow the stick.
- Telemetry does not say which is in use. A consumer that needs the driver's
  hands has to ask the user.

### How it is computed

`telemetry.SteeringWheel`, run by `ingest.Pipeline` on every frame:

- Up to 170 deg: `wheel_rotation`, as GT7 sends it.
- Past 170 deg: the mean of the two front-wheel angles times the steering ratio.
  `wheel_rotation` usually stops at 180 deg, but the front-wheel angles do not.
- The ratio is `wheel_rotation` divided by the mean front-wheel angle, taken from
  the latest frame between 90 and 170 deg. A ratio outside 0 to 45 is ignored.
- Loading, no car or another car clears the ratio.
- A value that is not finite is no reading.

`min` and `max` are -900 and 900. They only catch broken values, which are sent
as `null` and not clamped. They are not the car's full lock.

## Evidence

The 2026-12-25 recording (161,372 frames, three cars) and 22 older captures.

| Check | Result |
|---|---|
| About 90 deg held by eye, parked (car 1537) | reads 88 to 122 |
| About 180 deg held by eye, parked (car 2108) | reads 177 to 180 |
| Lock to lock, stopping at quarter-turn marks by eye, parked (car 3449) | 180 reads about 178 on both sides; 360 reads about 357 left and 353 to 356 right; the end stop reads 450.0 on both sides, flat for about 4 s |
| About 90 deg held by eye, moving (car 2108) | median 85 at 30-50 km/h, 82 at 50-75, 83 at 100-130 |
| Direction | + = left in the holds; four clockwise-track captures average negative and Interlagos (anticlockwise) positive |
| Full lock, estimated with each car's median ratio | car 1537: 450.7 left, 449.3 right; car 2108: 449.9 left; car 3449: 450.0 on both sides; car 396: 448.7 right |
| `wheel_rotation` against the estimate, 170 deg to its stop | at most 0.3 deg apart, except in the two captures below |
| Missing readings with a car and not loading | none in any capture |

Things that shaped the method:

- **Where `wheel_rotation` stops differs.** It is 180 deg in most cars, but 176 deg
  for car 396 in some captures, and `redbull-ring-20261017-WTC700-GTWS` reads up to
  241.8 deg. The switch at 170 is below all of them.
- **The ratio is not fixed per car id.** Car 396 has about 11.0 in most captures and
  14.6 in two. This is why the ratio is learned and not stored per car.
- **The latest ratio beats an average.** When loading ends, `wheel_rotation` returns
  from its old value at 30 deg per frame while the front wheels are already
  straight. Those frames give ratios in the thousands. A running mean over 10 to
  170 deg was up to 8.8 deg off in captures where the latest value was within 0.3.

## Limits

- Verified with one steering wheel in one session, with holds by eye.
- Past 170 deg the value is an estimate. It was checked by eye at 360 deg, parked, in
  one car. There was no separate hold between 360 deg and the end stop.
- **Not verified:** other steering wheels, steering assists, and angles past 180 deg
  while moving.
- The value stops where the in-game wheel stops, at 450 deg to each side. A real wheel
  with more rotation can keep turning while the value stays flat: the wheel base above
  turns to 540 deg, and the recording stays at 450.
- With a controller the value was reported to lag the stick by about 0.5 s and to
  respond less at speed. This was not measured again for this ADR.
- For up to about 6 frames (0.1 s) after loading ends, the value can still be the
  in-game wheel returning from its old position.
- In `redbull-ring-20261017-WTC700-GTWS` 31 frames of car 3405 have the two sources
  more than 2 deg apart, by up to 23 deg. In part `wheel_rotation` rests just below
  180 deg while the front wheels keep turning. In `type-c-onelap-video-company-capture`
  they are up to 4.1 deg apart. The cause is not known.
- `telemetry.ToCanonical` handles one frame at a time, so it leaves the field unset.

## Alternatives rejected

- **Send `wheel_rotation` alone:** it reads a constant 180 deg for everything from
  180 deg to full lock.
- **Always use the front wheels times the ratio:** the ratio is noisy at small angles,
  and there would be no value until the first large turn.
- **A table of ratios per car:** the same car id has more than one ratio.
- **Compute it in each consumer:** the result needs state between frames, and the
  consumers would drift apart.
- **`gt7.inputs.v2`:** no existing field changes meaning for a consumer that follows
  ADR 0002 rule 6.
