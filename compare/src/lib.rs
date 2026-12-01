//! Floorproof's comparator: pairs the fixtures of a planned and an observed placement
//! manifest by their stable id and reports what is missing, added and moved.
//!
//! * **missing**: the id is in the planned manifest but not in the observed one.
//! * **added**: the id is in the observed manifest but not in the planned one.
//! * **moved**: the id is in both and the fixture's horizontal displacement is strictly
//!   greater than 0.25 m. The frame is y-up, so horizontal means the x–z plane. The
//!   distance is rounded to whole micrometres before the test, so floating-point noise
//!   cannot decide a borderline case: 0.25 m plus noise is still 0.25 m.
//!
//! Vertical, type, dimension and colour changes are not findings. Findings are ordered by
//! kind (missing, added, moved), then by fixture id in byte order.
//!
//! Rejected input is reported as a [`CompareError`]: a stable [`ErrorCode`] plus a message
//! that names the manifest and the offending item or field.
//!
//! # Example
//!
//! ```
//! use floorproof_compare::{FindingKind, compare_json};
//!
//! let request = r##"{
//!   "planned": {"schema": "floorproof.manifest.v1", "frame": "store-7", "items": [
//!     {"id": "PED-01", "type": "pedestal",
//!      "dimensions": {"width": 0.8, "depth": 0.8, "height": 0.9},
//!      "position": {"x": 6.4, "y": 0, "z": 5.4}, "color": "#e63946"}]},
//!   "observed": {"schema": "floorproof.manifest.v1", "frame": "store-7", "items": [
//!     {"id": "PED-01", "type": "pedestal",
//!      "dimensions": {"width": 0.8, "depth": 0.8, "height": 0.9},
//!      "position": {"x": 7.12, "y": 0, "z": 6.36}, "color": "#e63946"}]}
//! }"##;
//!
//! let report = compare_json(request.as_bytes())?;
//! let finding = &report.findings[0];
//! assert_eq!(finding.id, "moved:PED-01");
//! assert_eq!(finding.kind, FindingKind::Moved);
//! assert_eq!(finding.displacement_m, Some(1.2));
//! # Ok::<(), floorproof_compare::CompareError>(())
//! ```

#![warn(missing_docs)]

mod compare;
mod error;
pub mod limits;
mod manifest;
mod parse;
mod strict;

pub use compare::{
    Counts, Displacement, Finding, FindingKind, MOVE_THRESHOLD_M, MOVE_THRESHOLD_UM, Report,
    compare,
};
pub use error::{CompareError, ErrorCode};
pub use manifest::{Dimensions, Item, Manifest, Position, Room, SCHEMA, Side, validate_manifest};
pub use parse::{Request, compare_json, parse_request};
