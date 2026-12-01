//! Pairing fixtures by id and classifying the differences.

use std::collections::HashMap;
use std::fmt;

use glam::Vec3Swizzles;
use serde::Serialize;

use crate::error::{CompareError, ErrorCode, quote};
use crate::manifest::{Item, Manifest, Position, Side, validate_manifest};

/// A fixture moved when its horizontal displacement, rounded to whole micrometres, is
/// strictly greater than this: 250 000 µm, i.e. 0.25 m.
pub const MOVE_THRESHOLD_UM: i64 = 250_000;

/// The movement threshold in metres (0.25), as reported in [`Report::threshold_m`].
pub const MOVE_THRESHOLD_M: f64 = MOVE_THRESHOLD_UM as f64 / 1e6;

/// The result of comparing a planned and an observed manifest.
#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct Report {
    /// The coordinate frame both manifests share.
    pub frame: String,
    /// The movement threshold in metres.
    pub threshold_m: f64,
    /// How many fixtures fall into each category.
    pub counts: Counts,
    /// Missing, then added, then moved fixtures; each group ordered by fixture id in byte
    /// order.
    pub findings: Vec<Finding>,
}

/// Fixture tallies. `planned = missing + moved + unchanged` and
/// `observed = added + moved + unchanged`.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
pub struct Counts {
    /// Items in the planned manifest.
    pub planned: usize,
    /// Items in the observed manifest.
    pub observed: usize,
    /// Planned fixtures absent from the observed manifest.
    pub missing: usize,
    /// Observed fixtures absent from the planned manifest.
    pub added: usize,
    /// Fixtures present in both that moved more than the threshold.
    pub moved: usize,
    /// Fixtures present in both that did not move.
    pub unchanged: usize,
}

/// The kinds of finding, in report order.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum FindingKind {
    /// In the plan, not found by the survey.
    Missing,
    /// Found by the survey, not in the plan.
    Added,
    /// In both, displaced horizontally by more than the threshold.
    Moved,
}

impl FindingKind {
    /// `"missing"`, `"added"` or `"moved"`.
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::Missing => "missing",
            Self::Added => "added",
            Self::Moved => "moved",
        }
    }
}

impl fmt::Display for FindingKind {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// One discrepancy between the plan and the survey.
#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct Finding {
    /// Stable id, `"<kind>:<fixture_id>"` such as `"moved:PED-01"`. Review decisions are
    /// keyed by it.
    pub id: String,
    /// What kind of discrepancy this is.
    pub kind: FindingKind,
    /// The fixture's id.
    pub fixture_id: String,
    /// The fixture's type: the observed item's for `added`, otherwise the planned item's.
    #[serde(rename = "type")]
    pub fixture_type: String,
    /// The planned item; `None` (`null`) when the fixture was added.
    pub planned: Option<Item>,
    /// The observed item; `None` (`null`) when the fixture is missing.
    pub observed: Option<Item>,
    /// Horizontal displacement in metres, to the micrometre; `moved` findings only.
    pub displacement_m: Option<f64>,
    /// Observed minus planned x in metres, to the micrometre; `moved` findings only.
    pub dx_m: Option<f64>,
    /// Observed minus planned z in metres, to the micrometre; `moved` findings only.
    pub dz_m: Option<f64>,
}

impl Finding {
    fn missing(planned: &Item) -> Self {
        Self::new(FindingKind::Missing, planned, Some(planned), None, None)
    }

    fn added(observed: &Item) -> Self {
        Self::new(FindingKind::Added, observed, None, Some(observed), None)
    }

    fn moved(planned: &Item, observed: &Item, displacement: Displacement) -> Self {
        Self::new(
            FindingKind::Moved,
            planned,
            Some(planned),
            Some(observed),
            Some(displacement),
        )
    }

    /// `subject` supplies the fixture's id and type.
    fn new(
        kind: FindingKind,
        subject: &Item,
        planned: Option<&Item>,
        observed: Option<&Item>,
        displacement: Option<Displacement>,
    ) -> Self {
        Self {
            id: format!("{kind}:{}", subject.id),
            kind,
            fixture_id: subject.id.clone(),
            fixture_type: subject.fixture_type.clone(),
            planned: planned.cloned(),
            observed: observed.cloned(),
            displacement_m: displacement.map(Displacement::distance_m),
            dx_m: displacement.map(Displacement::dx_m),
            dz_m: displacement.map(Displacement::dz_m),
        }
    }
}

/// How far a fixture lies from its planned spot on the floor, in whole micrometres.
///
/// Rounding first keeps floating-point noise out of the threshold test. A fixture moved
/// 0.15 m along x and 0.20 m along z measures 0.25000000000000006 m in binary floating
/// point at some coordinates, yet it moved exactly 0.25 m, which is not a move.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Displacement {
    /// Horizontal (x–z) distance, rounded to whole micrometres.
    pub distance_um: i64,
    /// Observed minus planned x, rounded to whole micrometres.
    pub dx_um: i64,
    /// Observed minus planned z, rounded to whole micrometres.
    pub dz_um: i64,
}

impl Displacement {
    /// Measures how far `observed` lies from `planned` across the floor, ignoring height.
    pub fn between(planned: Position, observed: Position) -> Self {
        // Project onto the floor: `xz()` keeps x in `x` and puts z in the 2-D `y`.
        let floor = (observed.to_dvec3() - planned.to_dvec3()).xz();
        Self {
            distance_um: micrometres(floor.length()),
            dx_um: micrometres(floor.x),
            dz_um: micrometres(floor.y),
        }
    }

    /// Whether this counts as a move: strictly more than 0.25 m.
    pub fn is_move(self) -> bool {
        self.distance_um > MOVE_THRESHOLD_UM
    }

    /// The distance in metres, e.g. exactly `1.2` for 1 200 000 µm.
    pub fn distance_m(self) -> f64 {
        metres(self.distance_um)
    }

    /// Observed minus planned x, in metres.
    pub fn dx_m(self) -> f64 {
        metres(self.dx_um)
    }

    /// Observed minus planned z, in metres.
    pub fn dz_m(self) -> f64 {
        metres(self.dz_um)
    }
}

/// Rounds metres to whole micrometres, half away from zero.
fn micrometres(metres: f64) -> i64 {
    // Validated positions keep every value far inside the i64 range.
    (metres * 1e6).round() as i64
}

/// Converts whole micrometres to metres. Dividing by 1e6, rather than multiplying by the
/// inexact 1e-6, yields the double nearest the decimal value, so 1 200 000 µm becomes
/// exactly `1.2` and prints as `1.2`.
fn metres(micrometres: i64) -> f64 {
    micrometres as f64 / 1e6
}

/// Compares a planned and an observed manifest.
///
/// Both manifests are validated with [`validate_manifest`], planned first, and must name
/// the same frame. Fixtures are paired by id; see the crate documentation for the rules.
///
/// # Errors
///
/// [`ErrorCode::InvalidManifest`] or [`ErrorCode::DuplicateId`] for a manifest that breaks
/// the format, [`ErrorCode::FrameMismatch`] when the frames differ.
pub fn compare(planned: &Manifest, observed: &Manifest) -> Result<Report, CompareError> {
    validate_manifest(Side::Planned, planned)?;
    validate_manifest(Side::Observed, observed)?;
    if planned.frame != observed.frame {
        return Err(CompareError::new(
            ErrorCode::FrameMismatch,
            format!(
                "planned manifest uses frame {} but observed manifest uses frame {}; \
                 both manifests must share one coordinate frame",
                quote(&planned.frame),
                quote(&observed.frame)
            ),
        ));
    }

    // Validation guarantees unique ids, so no item is lost when indexing.
    let planned_by_id = index_by_id(&planned.items);
    let observed_by_id = index_by_id(&observed.items);

    let mut findings = Vec::new();
    let mut unchanged = 0;
    for (id, planned_item) in &planned_by_id {
        match observed_by_id.get(id) {
            None => findings.push(Finding::missing(planned_item)),
            Some(observed_item) => {
                let displacement =
                    Displacement::between(planned_item.position, observed_item.position);
                if displacement.is_move() {
                    findings.push(Finding::moved(planned_item, observed_item, displacement));
                } else {
                    unchanged += 1;
                }
            }
        }
    }
    for (id, observed_item) in &observed_by_id {
        if !planned_by_id.contains_key(id) {
            findings.push(Finding::added(observed_item));
        }
    }
    // By kind (missing, added, moved), then by fixture id; `str` ordering is byte order.
    findings.sort_by(|a, b| {
        a.kind
            .cmp(&b.kind)
            .then_with(|| a.fixture_id.cmp(&b.fixture_id))
    });

    let count = |kind| findings.iter().filter(|f| f.kind == kind).count();
    let counts = Counts {
        planned: planned.items.len(),
        observed: observed.items.len(),
        missing: count(FindingKind::Missing),
        added: count(FindingKind::Added),
        moved: count(FindingKind::Moved),
        unchanged,
    };
    Ok(Report {
        frame: planned.frame.clone(),
        threshold_m: MOVE_THRESHOLD_M,
        counts,
        findings,
    })
}

fn index_by_id(items: &[Item]) -> HashMap<&str, &Item> {
    items.iter().map(|item| (item.id.as_str(), item)).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn threshold_is_a_quarter_metre() {
        assert_eq!(MOVE_THRESHOLD_M, 0.25);
        assert_eq!(metres(MOVE_THRESHOLD_UM), MOVE_THRESHOLD_M);
    }

    #[test]
    fn micrometre_rounding_is_symmetric() {
        assert_eq!(micrometres(0.2500004), 250_000);
        assert_eq!(micrometres(0.2500006), 250_001);
        assert_eq!(micrometres(-0.2500006), -250_001);
        assert_eq!(micrometres(0.0), 0);
    }

    #[test]
    fn metres_are_the_nearest_double() {
        assert_eq!(metres(1_200_000), 1.2);
        assert_eq!(metres(720_000), 0.72);
        assert_eq!(metres(-960_000), -0.96);
        assert_eq!(metres(250_001), 0.250001);
    }

    #[test]
    fn displacement_ignores_height() {
        let planned = Position {
            x: 1.0,
            y: 0.0,
            z: 1.0,
        };
        let observed = Position { y: 2.5, ..planned };
        assert_eq!(
            Displacement::between(planned, observed),
            Displacement {
                distance_um: 0,
                dx_um: 0,
                dz_um: 0
            }
        );
    }
}
