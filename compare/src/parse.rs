//! Reading the comparator request, with error messages that point at the culprit.
//!
//! The request is read in layers: the envelope first, keeping each manifest as raw JSON,
//! then each manifest with its items still raw, then each item. Every error therefore
//! knows which manifest and which item it belongs to. The positions serde_json reports are
//! dropped from manifest errors: the API re-encodes the JSON before it reaches the
//! comparator, so a line and column would point nowhere useful.

use serde::{Deserialize, Serialize};
use serde_json::error::Category;
use serde_json::value::RawValue;

use crate::compare::{Report, compare};
use crate::error::{CompareError, ErrorCode, quote};
use crate::limits::MAX_INPUT_BYTES;
use crate::manifest::{Item, Manifest, Room, Side, item_count_problem};
use crate::strict::{self, JsonObject, Object};

/// The comparator's input: `{"planned": <manifest>, "observed": <manifest>}`.
///
/// Read requests with [`parse_request`]: unlike a plain serde deserialization, it names
/// the manifest and item an error belongs to, and it refuses non-object forms at every
/// level, including the top.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Request {
    /// The planned reset.
    #[serde(deserialize_with = "strict::object")]
    pub planned: Manifest,
    /// The observed survey.
    #[serde(deserialize_with = "strict::object")]
    pub observed: Manifest,
}

impl JsonObject for Request {
    const EXPECTING: &'static str = r#"an object with "planned" and "observed" manifests"#;
}

/// [`Request`] with both manifests left as raw JSON.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Envelope<'a> {
    #[serde(borrow)]
    planned: &'a RawValue,
    #[serde(borrow)]
    observed: &'a RawValue,
}

impl JsonObject for Envelope<'_> {
    const EXPECTING: &'static str = <Request as JsonObject>::EXPECTING;
}

/// [`Manifest`] with its items left as raw JSON, so that each item can be parsed alone.
/// Building the `Manifest` below names every field, so a field added there cannot be
/// forgotten here.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct ManifestDoc<'a> {
    schema: String,
    frame: String,
    #[serde(default)]
    label: String,
    #[serde(default)]
    source: String,
    #[serde(default, deserialize_with = "strict::optional_object")]
    room: Option<Room>,
    #[serde(borrow)]
    items: Vec<&'a RawValue>,
}

impl JsonObject for ManifestDoc<'_> {
    const EXPECTING: &'static str = <Manifest as JsonObject>::EXPECTING;
}

/// Parses a request and compares its manifests: what the `floorproof-compare` binary does
/// with its standard input.
///
/// # Errors
///
/// Any error of [`parse_request`] or [`compare`].
pub fn compare_json(input: &[u8]) -> Result<Report, CompareError> {
    let request = parse_request(input)?;
    compare(&request.planned, &request.observed)
}

/// Parses `{"planned": <manifest>, "observed": <manifest>}`.
///
/// This checks the shape of the input only: types, required fields, and no unknown
/// fields or positional arrays anywhere. Values such as dimensions, colours and duplicate
/// ids are checked by [`validate_manifest`](crate::validate_manifest), which [`compare`]
/// runs. A leading UTF-8 byte order mark is ignored.
///
/// # Errors
///
/// * [`ErrorCode::TooLarge`]: more than [`MAX_INPUT_BYTES`] bytes.
/// * [`ErrorCode::InvalidJson`]: not UTF-8, not JSON, or not an object holding exactly
///   `planned` and `observed`.
/// * [`ErrorCode::InvalidManifest`]: a manifest or one of its items has the wrong shape;
///   the message names the manifest and, when it can, the item's index and id.
pub fn parse_request(input: &[u8]) -> Result<Request, CompareError> {
    if input.len() > MAX_INPUT_BYTES {
        return Err(CompareError::new(
            ErrorCode::TooLarge,
            format!(
                "input is larger than {} MiB ({MAX_INPUT_BYTES} bytes)",
                MAX_INPUT_BYTES / (1024 * 1024)
            ),
        ));
    }
    let text = std::str::from_utf8(input).map_err(|err| {
        CompareError::new(
            ErrorCode::InvalidJson,
            format!(
                "input is not valid UTF-8 (invalid byte sequence at offset {})",
                err.valid_up_to()
            ),
        )
    })?;
    // Some Windows editors start UTF-8 files with a byte order mark.
    let text = text.strip_prefix('\u{feff}').unwrap_or(text);

    // Reading the raw manifests scans all of the input, so any JSON syntax error surfaces
    // here, with a position that is meaningful for the input as a whole.
    let Object(envelope) = serde_json::from_str::<Object<Envelope<'_>>>(text).map_err(|err| {
        let message = match err.classify() {
            Category::Data => format!("invalid request: {err}"),
            Category::Syntax | Category::Eof | Category::Io => {
                format!("input is not valid JSON: {err}")
            }
        };
        CompareError::new(ErrorCode::InvalidJson, message)
    })?;

    Ok(Request {
        planned: parse_manifest(Side::Planned, envelope.planned)?,
        observed: parse_manifest(Side::Observed, envelope.observed)?,
    })
}

fn parse_manifest(side: Side, raw: &RawValue) -> Result<Manifest, CompareError> {
    let Object(doc) = serde_json::from_str::<Object<ManifestDoc<'_>>>(raw.get())
        .map_err(|err| CompareError::invalid_manifest(side, without_position(&err)))?;
    // Refuse an oversized manifest before parsing thousands of items.
    if let Some(problem) = item_count_problem(doc.items.len()) {
        return Err(CompareError::invalid_manifest(side, problem));
    }
    let items = doc
        .items
        .iter()
        .enumerate()
        .map(|(index, raw_item)| parse_item(side, index, raw_item))
        .collect::<Result<_, _>>()?;
    Ok(Manifest {
        schema: doc.schema,
        frame: doc.frame,
        label: doc.label,
        source: doc.source,
        room: doc.room,
        items,
    })
}

fn parse_item(side: Side, index: usize, raw: &RawValue) -> Result<Item, CompareError> {
    match serde_json::from_str::<Object<Item>>(raw.get()) {
        Ok(Object(item)) => Ok(item),
        Err(err) => {
            let location = match item_id(raw) {
                Some(id) => format!("item {} (items[{index}])", quote(&id)),
                None => format!("items[{index}]"),
            };
            Err(CompareError::invalid_manifest(
                side,
                format!("{location}: {}", without_position(&err)),
            ))
        }
    }
}

/// Reads just the `id` of an item that failed to parse, if it is a string, so that the
/// error can name the item.
fn item_id(raw: &RawValue) -> Option<String> {
    // Other fields are ignored: this is only a best-effort label for the message.
    #[derive(Deserialize)]
    struct IdOnly {
        id: Option<String>,
    }

    impl JsonObject for IdOnly {
        const EXPECTING: &'static str = <Item as JsonObject>::EXPECTING;
    }

    let Object(item) = serde_json::from_str::<Object<IdOnly>>(raw.get()).ok()?;
    item.id
}

/// The error's message without the " at line L column C" that serde_json appends.
fn without_position(err: &serde_json::Error) -> String {
    let message = err.to_string();
    if err.line() == 0 {
        return message;
    }
    let position = format!(" at line {} column {}", err.line(), err.column());
    match message.strip_suffix(&position) {
        Some(bare) => bare.to_owned(),
        None => message,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn without_position_strips_the_location() {
        let err = serde_json::from_str::<Object<Item>>("{\n \"id\": 5}").unwrap_err();
        assert!(err.line() > 0);
        assert_eq!(
            without_position(&err),
            "invalid type: integer `5`, expected a string"
        );
    }

    #[test]
    fn item_id_is_best_effort() {
        let raw = |json: &str| -> Box<RawValue> { RawValue::from_string(json.to_owned()).unwrap() };
        assert_eq!(
            item_id(&raw(r#"{"id": "PED-01", "colour": 1}"#)).as_deref(),
            Some("PED-01")
        );
        assert_eq!(item_id(&raw(r#"{"id": 5}"#)), None);
        assert_eq!(item_id(&raw(r#"{"type": "rack"}"#)), None);
        assert_eq!(item_id(&raw(r#"["PED-01"]"#)), None);
    }
}
