import * as T from "three";

// Both docks face north (-Z). A southbound trip needs room past the
// destination for a final turn, even if the two docks share a longitude.
export function flightPath(from, to, returning) {
  const offset = (base, x, y, z) => base.clone().add(new T.Vector3(x, y, z));
  const dx = to.x - from.x,
    dz = to.z - from.z;
  const path = [from];
  if (returning) {
    const side = dx >= 0 ? 1 : -1;
    const outside = side * Math.max(13, Math.abs(dx) * 0.55);
    path.push(
      offset(from, side * 3, 2, -3),
      offset(from, side * 10, 5, 0),
      offset(to, outside, 3, 2),
      offset(to, outside * 0.55, 2, 8),
      offset(to, 0, 0, 5),
    );
  } else if (dz > -5) {
    // Start the cross-island leg above the beach, climb over the channel
    // and bank onto the next approach from seaward.
    path.push(
      offset(from, dx * 0.17, 2, -2),
      from
        .clone()
        .lerp(to, 0.5)
        .add(new T.Vector3(0, 5, 0)),
      offset(to, -dx * 0.21, 1.8, 4),
    );
  } else {
    path.push(
      offset(from, dx * 0.17, 1, dz * 0.31),
      offset(to, -dx * 0.23, 1.7, -dz * 0.32),
    );
  }
  path.push(to);
  return new T.CatmullRomCurve3(path);
}

export function pose(curve, u) {
  const direction = curve.getTangentAt(u);
  const ahead = curve.getTangentAt(Math.min(1, u + 0.08));
  const behind = curve.getTangentAt(Math.max(0, u - 0.08));
  const turn = behind.cross(ahead).y;
  return { position: curve.getPointAt(u), direction, bank: turn * 0.62 };
}

// Object3D.lookAt aims local +Z. The cockpit points down local -Z.
export function fly(body, curve, u, pan, lift) {
  const { position, direction, bank } = pose(curve, u);
  body.position.copy(position);
  body.lookAt(position.clone().sub(direction));
  body.rotateZ(bank - pan * 0.48);
  body.rotateX(lift * 0.13);
}
