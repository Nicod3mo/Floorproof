//! The placement manifest (`floorproof.manifest.v1`) and its validation rules.

use std::collections::HashMap;
use std::fmt;

use glam::DVec3;
use serde::{Deserialize, Serialize};

use crate::error::{CompareError, ErrorCode, quote};
use crate::limits::{
    MAX_DIMENSION_M, MAX_FRAME_CHARS, MAX_HORIZONTAL_M, MAX_ID_CHARS, MAX_ITEMS, MAX_LABEL_CHARS,
    MAX_ROOM_M, MAX_SOURCE_CHARS, MAX_TYPE_CHARS, MAX_VERTICAL_M,
};
use crate::strict::{self, JsonObject};

/// The `schema` value of every manifest this crate reads.
pub const SCHEMA: &str = "floorproof.manifest.v1";

/// Which manifest of a pair something belongs to.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum Side {
    /// The planned reset: where the fixtures should be.
    Planned,
    /// The observed survey: where the fixtures were found.
    Observed,
}

impl Side {
    /// `"planned"` or `"observed"`.
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::Planned => "planned",
            Self::Observed => "observed",
        }
    }
}

impl fmt::Display for Side {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// One state of a store: every fixture, placed in a named coordinate frame.
///
/// The frame is right-handed and y-up, in metres; the floor is the x–z plane.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Manifest {
    /// Format identifier; must be [`SCHEMA`].
    pub schema: String,
    /// Names the shared coordinate frame. Both manifests of a pair must use the same one.
    pub frame: String,
    /// Display label, e.g. "Planned reset". Not compared.
    #[serde(default)]
    pub label: String,
    /// Where the manifest came from, e.g. `plan`, `survey` or `synthetic-survey`. Not
    /// compared.
    #[serde(default)]
    pub source: String,
    /// Room shell for rendering. Not compared.
    #[serde(
        default,
        deserialize_with = "strict::optional_object",
        skip_serializing_if = "Option::is_none"
    )]
    pub room: Option<Room>,
    /// The fixtures. Each `id` must be unique within the manifest.
    #[serde(deserialize_with = "strict::objects")]
    pub items: Vec<Item>,
}

/// Size of the room shell in metres; used for rendering only.
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Room {
    /// Extent along x.
    pub width: f64,
    /// Extent along z.
    pub depth: f64,
    /// Extent along y.
    pub height: f64,
}

/// One fixture, identified by a stable id.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Item {
    /// Stable fixture id: the key that pairs a planned fixture with its observed self.
    pub id: String,
    /// Fixture type, e.g. `shelving`, `rack`, `table`, `pedestal` or `register`.
    #[serde(rename = "type")]
    pub fixture_type: String,
    /// Size of the fixture's bounding box.
    #[serde(deserialize_with = "strict::object")]
    pub dimensions: Dimensions,
    /// Centre of the fixture's footprint, at its base.
    #[serde(deserialize_with = "strict::object")]
    pub position: Position,
    /// Display colour as `#rrggbb` hex, in either case.
    pub color: String,
}

/// Fixture size in metres. Fixtures are axis-aligned; one turned by 90° swaps its width
/// and depth.
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Dimensions {
    /// Extent along x.
    pub width: f64,
    /// Extent along z.
    pub depth: f64,
    /// Extent along y.
    pub height: f64,
}

/// A point in the shared frame, in metres, with y up.
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Position {
    /// Horizontal coordinate along the room's width.
    pub x: f64,
    /// Height above the floor.
    pub y: f64,
    /// Horizontal coordinate along the room's depth.
    pub z: f64,
}

impl Position {
    /// The position as a glam vector.
    pub fn to_dvec3(self) -> DVec3 {
        DVec3::new(self.x, self.y, self.z)
    }
}

impl JsonObject for Manifest {
    const EXPECTING: &'static str = "a floorproof.manifest.v1 manifest object";
}

impl JsonObject for Room {
    const EXPECTING: &'static str =
        r#"a room object such as {"width": 12, "depth": 8, "height": 3.2}"#;
}

impl JsonObject for Item {
    const EXPECTING: &'static str =
        "a fixture object with id, type, dimensions, position and color";
}

impl JsonObject for Dimensions {
    const EXPECTING: &'static str =
        r#"a dimensions object such as {"width": 0.8, "depth": 0.8, "height": 0.9}"#;
}

impl JsonObject for Position {
    const EXPECTING: &'static str = r#"a position object such as {"x": 6.4, "y": 0, "z": 5.4}"#;
}

/// Checks a manifest against the `floorproof.manifest.v1` rules.
///
/// The first problem wins, in document order: the manifest's own fields, then each item
/// in turn (its id, then `type`, `dimensions`, `position` and `color`).
///
/// # Errors
///
/// [`ErrorCode::DuplicateId`] when an id is used twice, otherwise
/// [`ErrorCode::InvalidManifest`]. The message starts with the manifest's name and points
/// at the item and field at fault.
pub fn validate_manifest(side: Side, manifest: &Manifest) -> Result<(), CompareError> {
    let invalid = |detail: String| CompareError::invalid_manifest(side, detail);

    if manifest.schema != SCHEMA {
        return Err(invalid(format!(
            "`schema` must be {} (got {})",
            quote(SCHEMA),
            quote(&manifest.schema)
        )));
    }
    for (field, value, min, max) in [
        ("frame", &manifest.frame, 1, MAX_FRAME_CHARS),
        ("label", &manifest.label, 0, MAX_LABEL_CHARS),
        ("source", &manifest.source, 0, MAX_SOURCE_CHARS),
    ] {
        if let Some(problem) = length_problem(value, min, max) {
            return Err(invalid(format!("`{field}` {problem}")));
        }
    }
    if let Some(room) = &manifest.room {
        let Room {
            width,
            depth,
            height,
        } = *room;
        for (field, value) in [("width", width), ("depth", depth), ("height", height)] {
            if !is_positive_at_most(value, MAX_ROOM_M) {
                return Err(invalid(format!(
                    "`room.{field}` must be greater than 0 and at most {MAX_ROOM_M} metres \
                     (got {value:?})"
                )));
            }
        }
    }
    if let Some(problem) = item_count_problem(manifest.items.len()) {
        return Err(invalid(problem));
    }

    let mut first_index: HashMap<&str, usize> = HashMap::with_capacity(manifest.items.len());
    for (index, item) in manifest.items.iter().enumerate() {
        if let Some(problem) = length_problem(&item.id, 1, MAX_ID_CHARS) {
            return Err(invalid(format!("`items[{index}].id` {problem}")));
        }
        if item.id.chars().any(char::is_control) {
            return Err(invalid(format!(
                "`items[{index}].id` must not contain control characters (got {})",
                quote(&item.id)
            )));
        }
        if let Some(first) = first_index.insert(&item.id, index) {
            return Err(CompareError::new(
                ErrorCode::DuplicateId,
                format!(
                    "{side} manifest: fixture id {} is used more than once \
                     (items[{first}] and items[{index}]); ids must be unique within a manifest",
                    quote(&item.id)
                ),
            ));
        }
        if let Err(problem) = check_item_fields(item) {
            return Err(invalid(format!(
                "item {} (items[{index}]): {problem}",
                quote(&item.id)
            )));
        }
    }
    Ok(())
}

/// Describes the problem with an item count above [`MAX_ITEMS`], if there is one. The
/// parser checks this before it reads the items, so it lives apart from the other rules.
pub(crate) fn item_count_problem(count: usize) -> Option<String> {
    (count > MAX_ITEMS)
        .then(|| format!("`items` holds {count} fixtures; at most {MAX_ITEMS} are allowed"))
}

/// Checks an item's `type`, `dimensions`, `position` and `color`; the error names the
/// field at fault.
fn check_item_fields(item: &Item) -> Result<(), String> {
    if let Some(problem) = length_problem(&item.fixture_type, 1, MAX_TYPE_CHARS) {
        return Err(format!("`type` {problem}"));
    }
    let Dimensions {
        width,
        depth,
        height,
    } = item.dimensions;
    for (field, value) in [("width", width), ("depth", depth), ("height", height)] {
        if !is_positive_at_most(value, MAX_DIMENSION_M) {
            return Err(format!(
                "`dimensions.{field}` must be greater than 0 and at most {MAX_DIMENSION_M} \
                 metres (got {value:?})"
            ));
        }
    }
    let Position { x, y, z } = item.position;
    for (field, value, max) in [
        ("x", x, MAX_HORIZONTAL_M),
        ("y", y, MAX_VERTICAL_M),
        ("z", z, MAX_HORIZONTAL_M),
    ] {
        if !is_within(value, max) {
            return Err(format!(
                "`position.{field}` must be a finite number from -{max} to {max} metres \
                 (got {value:?})"
            ));
        }
    }
    if !is_hex_colour(&item.color) {
        return Err(format!(
            "`color` must be a hex colour of the form \"#rrggbb\" (got {})",
            quote(&item.color)
        ));
    }
    Ok(())
}

/// Describes how `value` breaks a length limit of `min..=max` characters, if it does.
fn length_problem(value: &str, min: usize, max: usize) -> Option<String> {
    let chars = value.chars().count();
    if (min..=max).contains(&chars) {
        None
    } else if min == 0 {
        Some(format!(
            "must be at most {max} characters long (got {chars})"
        ))
    } else {
        Some(format!(
            "must be {min} to {max} characters long (got {chars})"
        ))
    }
}

/// Whether `value` lies in `(0, max]`; false for NaN and infinities.
fn is_positive_at_most(value: f64, max: f64) -> bool {
    value > 0.0 && value <= max
}

/// Whether `value` lies in `[-max, max]`; false for NaN and infinities.
fn is_within(value: f64, max: f64) -> bool {
    value.abs() <= max
}

/// Whether `value` is `#` followed by exactly six hex digits, in either case.
fn is_hex_colour(value: &str) -> bool {
    value
        .strip_prefix('#')
        .is_some_and(|hex| hex.len() == 6 && hex.bytes().all(|b| b.is_ascii_hexdigit()))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hex_colours() {
        for good in ["#e63946", "#E63946", "#AbCdEf", "#000000"] {
            assert!(is_hex_colour(good), "{good} should be accepted");
        }
        for bad in [
            "e63946",
            "#e6394",
            "#e639466",
            "#e6394g",
            "#ｅ63946",
            "",
            "#",
            " #e63946",
        ] {
            assert!(!is_hex_colour(bad), "{bad:?} should be rejected");
        }
    }

    #[test]
    fn ranges_reject_nan_and_infinities() {
        for value in [f64::NAN, f64::INFINITY, f64::NEG_INFINITY] {
            assert!(!is_positive_at_most(value, 50.0));
            assert!(!is_within(value, 10_000.0));
        }
        assert!(is_positive_at_most(50.0, 50.0));
        assert!(!is_positive_at_most(0.0, 50.0));
        assert!(!is_positive_at_most(-0.0, 50.0));
        assert!(is_within(-10_000.0, 10_000.0));
    }

    #[test]
    fn lengths_count_characters_not_bytes() {
        assert_eq!(length_problem(&"é".repeat(64), 1, 64), None);
        assert_eq!(
            length_problem(&"é".repeat(65), 1, 64).as_deref(),
            Some("must be 1 to 64 characters long (got 65)")
        );
        assert_eq!(
            length_problem("", 1, 64).as_deref(),
            Some("must be 1 to 64 characters long (got 0)")
        );
        assert_eq!(
            length_problem(&"a".repeat(201), 0, 200).as_deref(),
            Some("must be at most 200 characters long (got 201)")
        );
    }
}
