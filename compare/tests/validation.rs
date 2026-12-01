//! Rejected input: every error has a stable code, and its message names the manifest and
//! the offending id or field.

mod common;

use common::{
    FRAME, assert_rejected, compare_both, compare_value, item, manifest, request_json,
    sample_manifest, sample_request,
};
use floorproof_compare::limits::{MAX_INPUT_BYTES, MAX_ITEMS};
use floorproof_compare::{
    CompareError, ErrorCode, Item, Manifest, Report, Room, compare, compare_json,
};
use serde_json::{Value, json};

/// The sample manifest as the plan, and a modified copy as the survey.
fn observed_with(change: impl FnOnce(&mut Manifest)) -> (Manifest, Manifest) {
    let mut observed = sample_manifest();
    change(&mut observed);
    (sample_manifest(), observed)
}

/// The sample request with one change applied to its JSON.
fn request_with(change: impl FnOnce(&mut Value)) -> Value {
    let mut request = sample_request();
    change(&mut request);
    request
}

/// Asserts that `change` to the sample request's JSON makes a manifest invalid, with a
/// message that mentions every fragment.
#[track_caller]
fn assert_invalid_manifest(change: impl FnOnce(&mut Value), fragments: &[&str]) {
    assert_rejected(
        compare_value(&request_with(change)),
        ErrorCode::InvalidManifest,
        fragments,
    );
}

/// Removes `key` from a JSON object, which must have it.
fn remove(object: &mut Value, key: &str) {
    let removed = object.as_object_mut().and_then(|o| o.remove(key));
    assert!(removed.is_some(), "there is no `{key}` to remove");
}

/// Gives both manifests the same text of `length` characters in one field, so that only
/// its length can be wrong, and compares them.
fn compare_with_text(
    set: impl Fn(&mut Manifest, String),
    length: usize,
) -> Result<Report, CompareError> {
    let mut planned = sample_manifest();
    let mut observed = sample_manifest();
    set(&mut planned, "f".repeat(length));
    set(&mut observed, "f".repeat(length));
    compare_both(&planned, &observed)
}

/// `count` distinct one-metre tables on a grid.
fn many_items(count: usize) -> Vec<Item> {
    (0..count)
        .map(|i| item(&format!("FIX-{i:05}"), (i % 100) as f64, (i / 100) as f64))
        .collect()
}

// ---- Duplicate ids -------------------------------------------------------------------

#[test]
fn duplicate_id_in_the_planned_manifest() {
    let mut planned = sample_manifest();
    planned.items.push(item("TABLE-01", 8.0, 6.0));
    assert_rejected(
        compare_both(&planned, &sample_manifest()),
        ErrorCode::DuplicateId,
        &["planned manifest", r#""TABLE-01""#, "items[0] and items[3]"],
    );
}

#[test]
fn duplicate_id_in_the_observed_manifest() {
    let (planned, observed) = observed_with(|m| m.items.push(item("RACK-01", 8.0, 6.0)));
    assert_rejected(
        compare_both(&planned, &observed),
        ErrorCode::DuplicateId,
        &["observed manifest", r#""RACK-01""#, "items[1] and items[3]"],
    );
}

#[test]
fn ids_are_compared_exactly() {
    // Case and whitespace make different ids, so none of these is a duplicate.
    let planned = manifest(vec![
        item("rack-01", 1.0, 1.0),
        item("RACK-01", 2.0, 1.0),
        item("RACK-01 ", 3.0, 1.0),
    ]);
    let report = compare_both(&planned, &planned).expect("the ids are distinct");
    assert_eq!(report.counts.unchanged, 3);
}

// ---- Coordinate frames ---------------------------------------------------------------

#[test]
fn mismatched_frames() {
    let (planned, observed) = observed_with(|m| m.frame = "another-store".to_owned());
    assert_rejected(
        compare_both(&planned, &observed),
        ErrorCode::FrameMismatch,
        &[
            r#"planned manifest uses frame "test-boutique""#,
            r#"observed manifest uses frame "another-store""#,
        ],
    );
}

#[test]
fn frames_must_match_exactly() {
    for frame in ["Test-Boutique", "test-boutique ", "test_boutique"] {
        let (planned, observed) = observed_with(|m| m.frame = frame.to_owned());
        assert_rejected(
            compare_both(&planned, &observed),
            ErrorCode::FrameMismatch,
            &[FRAME],
        );
    }
}

// ---- Manifest fields -----------------------------------------------------------------

#[test]
fn wrong_schema() {
    let mut planned = sample_manifest();
    planned.schema = "floorproof.manifest.v2".to_owned();
    assert_rejected(
        compare_both(&planned, &sample_manifest()),
        ErrorCode::InvalidManifest,
        &[
            "planned manifest",
            "`schema`",
            r#""floorproof.manifest.v1""#,
            r#""floorproof.manifest.v2""#,
        ],
    );
}

#[test]
fn frame_length() {
    let frame = |m: &mut Manifest, value| m.frame = value;
    for (length, got) in [(0, "(got 0)"), (129, "(got 129)")] {
        assert_rejected(
            compare_with_text(frame, length),
            ErrorCode::InvalidManifest,
            &[
                "planned manifest: `frame` must be 1 to 128 characters long",
                got,
            ],
        );
    }
    compare_with_text(frame, 128).expect("128 characters is the inclusive limit");
}

#[test]
fn label_and_source_lengths() {
    let label = |m: &mut Manifest, value| m.label = value;
    let source = |m: &mut Manifest, value| m.source = value;
    assert_rejected(
        compare_with_text(label, 201),
        ErrorCode::InvalidManifest,
        &["planned manifest: `label` must be at most 200 characters long (got 201)"],
    );
    assert_rejected(
        compare_with_text(source, 65),
        ErrorCode::InvalidManifest,
        &["planned manifest: `source` must be at most 64 characters long (got 65)"],
    );
    for length in [0, 64] {
        compare_with_text(label, length).expect("an allowed label");
        compare_with_text(source, length).expect("an allowed source");
    }
    compare_with_text(label, 200).expect("200 characters is the inclusive limit");
}

#[test]
fn label_source_and_room_are_optional() {
    let request = request_with(|r| {
        for side in ["planned", "observed"] {
            let manifest = r[side].as_object_mut().expect("a manifest object");
            manifest.remove("label");
            manifest.remove("source");
            manifest.remove("room");
        }
    });
    compare_value(&request).expect("optional fields may be left out");
    let request = request_with(|r| r["planned"]["room"] = Value::Null);
    compare_value(&request).expect("a null room means no room");
}

#[test]
fn room_dimensions() {
    let room = |width, depth, height| {
        Some(Room {
            width,
            depth,
            height,
        })
    };
    let mut planned = sample_manifest();
    planned.room = room(12.0, 8.0, 3.2);
    compare_both(&planned, &sample_manifest()).expect("a normal room");
    planned.room = room(200.0, 200.0, 200.0);
    compare_both(&planned, &sample_manifest()).expect("200 m is the inclusive limit");

    for (bad, field) in [
        (room(0.0, 8.0, 3.2), "`room.width`"),
        (room(12.0, -8.0, 3.2), "`room.depth`"),
        (room(12.0, 8.0, 200.5), "`room.height`"),
    ] {
        planned.room = bad;
        assert_rejected(
            compare_both(&planned, &sample_manifest()),
            ErrorCode::InvalidManifest,
            &["planned manifest", field],
        );
    }
    planned.room = room(f64::NAN, 8.0, 3.2);
    assert_rejected(
        compare(&planned, &sample_manifest()),
        ErrorCode::InvalidManifest,
        &["`room.width`", "(got NaN)"],
    );
}

#[test]
fn too_many_items() {
    let (planned, observed) = observed_with(|m| m.items = many_items(MAX_ITEMS + 1));
    assert_rejected(
        compare_both(&planned, &observed),
        ErrorCode::InvalidManifest,
        &["observed manifest", "5001 fixtures", "at most 5000"],
    );
}

#[test]
fn five_thousand_items_are_allowed() {
    let full = manifest(many_items(MAX_ITEMS));
    let report = compare_both(&full, &full).expect("5000 items is the inclusive limit");
    assert_eq!(report.counts.unchanged, MAX_ITEMS);
}

// ---- Item fields ---------------------------------------------------------------------

#[test]
fn empty_and_overlong_ids() {
    for (id, got) in [(String::new(), "(got 0)"), ("A".repeat(65), "(got 65)")] {
        let mut planned = sample_manifest();
        planned.items[0].id = id;
        assert_rejected(
            compare_both(&planned, &sample_manifest()),
            ErrorCode::InvalidManifest,
            &[
                "planned manifest",
                "`items[0].id` must be 1 to 64 characters long",
                got,
            ],
        );
    }
}

#[test]
fn ids_are_limited_in_characters_not_bytes() {
    // 64 two-byte characters: 128 bytes, still within the limit.
    let long = manifest(vec![item(&"é".repeat(64), 1.0, 1.0)]);
    compare_both(&long, &long).expect("64 characters is the inclusive limit");
}

#[test]
fn ids_with_control_characters() {
    for id in ["A\u{0}B", "TAB\tID", "LINE\n", "DEL\u{7f}", "NEL\u{85}"] {
        let (planned, observed) = observed_with(|m| m.items[1].id = id.to_owned());
        assert_rejected(
            compare_both(&planned, &observed),
            ErrorCode::InvalidManifest,
            &[
                "observed manifest",
                "`items[1].id` must not contain control characters",
            ],
        );
    }
}

#[test]
fn empty_and_overlong_types() {
    for (fixture_type, got) in [(String::new(), "(got 0)"), ("t".repeat(33), "(got 33)")] {
        let mut planned = sample_manifest();
        planned.items[0].fixture_type = fixture_type;
        assert_rejected(
            compare_both(&planned, &sample_manifest()),
            ErrorCode::InvalidManifest,
            &[
                r#"planned manifest: item "TABLE-01" (items[0]): `type` must be 1 to 32 characters long"#,
                got,
            ],
        );
    }
    let mut planned = sample_manifest();
    planned.items[0].fixture_type = "t".repeat(32);
    compare_both(&planned, &sample_manifest()).expect("32 characters is the inclusive limit");
}

#[test]
fn bad_colours() {
    for colour in [
        "red", "#12345", "#1234567", "#12345g", "123456", "", "#", " #e63946", "#e63946 ",
    ] {
        let (planned, observed) = observed_with(|m| m.items[2].color = colour.to_owned());
        assert_rejected(
            compare_both(&planned, &observed),
            ErrorCode::InvalidManifest,
            &[
                r#"observed manifest: item "PED-01" (items[2]): `color` must be a hex colour"#,
                &format!("(got {colour:?})"),
            ],
        );
    }
}

#[test]
fn hex_colours_are_case_insensitive() {
    for colour in ["#E63946", "#e63946", "#AbCdEf", "#000000"] {
        let (planned, observed) = observed_with(|m| m.items[2].color = colour.to_owned());
        compare_both(&planned, &observed).expect("a valid hex colour");
    }
}

#[test]
fn non_positive_dimensions() {
    for (field, value) in [("width", 0.0), ("depth", -0.5), ("height", -0.0)] {
        let mut planned = sample_manifest();
        let dimensions = &mut planned.items[0].dimensions;
        match field {
            "width" => dimensions.width = value,
            "depth" => dimensions.depth = value,
            _ => dimensions.height = value,
        }
        assert_rejected(
            compare_both(&planned, &sample_manifest()),
            ErrorCode::InvalidManifest,
            &[
                r#"planned manifest: item "TABLE-01" (items[0])"#,
                &format!("`dimensions.{field}` must be greater than 0 and at most 50 metres"),
            ],
        );
    }
}

#[test]
fn oversize_dimensions() {
    for value in [50.000001, 1e9] {
        let mut planned = sample_manifest();
        planned.items[0].dimensions.depth = value;
        assert_rejected(
            compare_both(&planned, &sample_manifest()),
            ErrorCode::InvalidManifest,
            &[r#"item "TABLE-01" (items[0])"#, "`dimensions.depth`"],
        );
    }
    let mut planned = sample_manifest();
    planned.items[0].dimensions.height = 50.0;
    planned.items[0].dimensions.width = 0.001;
    compare_both(&planned, &sample_manifest()).expect("50 m is the inclusive limit");
}

#[test]
fn non_finite_positions() {
    // JSON cannot carry NaN or infinity, so this goes through the typed API only.
    for (axis, value) in [
        ("x", f64::NAN),
        ("y", f64::INFINITY),
        ("z", f64::NEG_INFINITY),
    ] {
        let mut planned = sample_manifest();
        let position = &mut planned.items[1].position;
        match axis {
            "x" => position.x = value,
            "y" => position.y = value,
            _ => position.z = value,
        }
        assert_rejected(
            compare(&planned, &sample_manifest()),
            ErrorCode::InvalidManifest,
            &[
                r#"planned manifest: item "RACK-01" (items[1])"#,
                &format!("`position.{axis}` must be a finite number"),
            ],
        );
    }
}

#[test]
fn huge_positions() {
    #[track_caller]
    fn assert_pedestal_rejected(change: impl FnOnce(&mut Item), message: &str) {
        let (planned, observed) = observed_with(|m| change(&mut m.items[2]));
        assert_rejected(
            compare_both(&planned, &observed),
            ErrorCode::InvalidManifest,
            &[r#"observed manifest: item "PED-01" (items[2])"#, message],
        );
    }

    assert_pedestal_rejected(
        |i| i.position.x = 10_000.5,
        "`position.x` must be a finite number from -10000 to 10000 metres (got 10000.5)",
    );
    assert_pedestal_rejected(
        |i| i.position.z = -10_001.0,
        "`position.z` must be a finite number from -10000 to 10000 metres (got -10001.0)",
    );
    assert_pedestal_rejected(
        |i| i.position.y = 1_000.5,
        "`position.y` must be a finite number from -1000 to 1000 metres (got 1000.5)",
    );
    assert_pedestal_rejected(|i| i.position.x = 1e300, "(got 1e300)");
}

#[test]
fn position_limits_are_inclusive() {
    let (planned, observed) = observed_with(|m| {
        m.items[0].position.x = 10_000.0;
        m.items[1].position.z = -10_000.0;
        m.items[2].position.y = -1_000.0;
    });
    compare_both(&planned, &observed).expect("the limits themselves are allowed");
}

#[test]
fn numbers_beyond_f64_range() {
    // 1e400 is valid JSON syntax but no double can hold it.
    let request = request_with(|r| r["planned"]["items"][0]["position"]["x"] = json!(123.456));
    let text = request.to_string().replace("123.456", "1e400");
    assert_rejected(
        compare_json(text.as_bytes()),
        ErrorCode::InvalidManifest,
        &[
            r#"planned manifest: item "TABLE-01" (items[0])"#,
            "number out of range",
        ],
    );
}

// ---- Shape of the JSON ---------------------------------------------------------------

#[test]
fn unknown_fields_are_rejected_at_every_level() {
    assert_invalid_manifest(
        |r| r["planned"]["colour"] = json!("#ffffff"),
        &["planned manifest: unknown field `colour`"],
    );
    assert_invalid_manifest(
        |r| r["observed"]["items"][1]["colour"] = json!("#ffffff"),
        &[r#"observed manifest: item "RACK-01" (items[1]): unknown field `colour`"#],
    );
    assert_invalid_manifest(
        |r| r["planned"]["items"][0]["dimensions"]["length"] = json!(1),
        &[r#"planned manifest: item "TABLE-01" (items[0]): unknown field `length`"#],
    );
    assert_invalid_manifest(
        |r| r["observed"]["items"][2]["position"]["w"] = json!(0),
        &[r#"observed manifest: item "PED-01" (items[2]): unknown field `w`"#],
    );
    assert_invalid_manifest(
        |r| r["planned"]["room"] = json!({"width": 12, "depth": 8, "height": 3.2, "floor": "oak"}),
        &["planned manifest: unknown field `floor`"],
    );
}

#[test]
fn positional_arrays_are_rejected() {
    // Serde would read a struct from an array of its field values; the format does not.
    assert_invalid_manifest(
        |r| r["planned"]["items"][0]["position"] = json!([1.0, 0.0, 1.0]),
        &[
            r#"planned manifest: item "TABLE-01" (items[0])"#,
            "expected a position object",
        ],
    );
    assert_invalid_manifest(
        |r| r["planned"]["items"][0]["dimensions"] = json!([1.0, 1.0, 1.0]),
        &[
            r#"planned manifest: item "TABLE-01" (items[0])"#,
            "expected a dimensions object",
        ],
    );
    assert_invalid_manifest(
        |r| r["planned"]["room"] = json!([12, 8, 3.2]),
        &["planned manifest", "expected a room object"],
    );
    assert_invalid_manifest(
        |r| {
            r["observed"]["items"][1] = json!([
                "RACK-01", "rack",
                {"width": 1, "depth": 1, "height": 1},
                {"x": 3, "y": 0, "z": 1},
                "#9aa5b1"
            ]);
        },
        &["observed manifest: items[1]: invalid type: sequence, expected a fixture object"],
    );
    assert_invalid_manifest(
        |r| r["planned"] = json!(["floorproof.manifest.v1", "test-boutique", "", "", null, []]),
        &["planned manifest: invalid type: sequence, expected a floorproof.manifest.v1 manifest"],
    );
}

#[test]
fn missing_required_fields() {
    assert_invalid_manifest(
        |r| remove(&mut r["planned"], "schema"),
        &["planned manifest: missing field `schema`"],
    );
    assert_invalid_manifest(
        |r| remove(&mut r["planned"], "frame"),
        &["planned manifest: missing field `frame`"],
    );
    assert_invalid_manifest(
        |r| remove(&mut r["observed"], "items"),
        &["observed manifest: missing field `items`"],
    );
    assert_invalid_manifest(
        |r| remove(&mut r["observed"]["items"][2], "color"),
        &[r#"observed manifest: item "PED-01" (items[2]): missing field `color`"#],
    );
    // Without an id, the message falls back to the item's index.
    assert_invalid_manifest(
        |r| remove(&mut r["observed"]["items"][1], "id"),
        &["observed manifest: items[1]: missing field `id`"],
    );
}

#[test]
fn wrong_value_types() {
    assert_invalid_manifest(
        |r| r["planned"]["items"][0]["dimensions"]["width"] = json!("1.2"),
        &[r#"planned manifest: item "TABLE-01" (items[0]): invalid type: string "1.2""#],
    );
    assert_invalid_manifest(
        |r| r["planned"]["items"][0]["id"] = json!(7),
        &["planned manifest: items[0]: invalid type: integer `7`, expected a string"],
    );
    assert_invalid_manifest(
        |r| r["planned"]["items"] = json!({}),
        &["planned manifest: invalid type: map, expected a sequence"],
    );
    assert_invalid_manifest(
        |r| r["planned"]["label"] = Value::Null,
        &["planned manifest: invalid type: null, expected a string"],
    );
    assert_invalid_manifest(
        |r| r["observed"] = Value::Null,
        &["observed manifest: invalid type: null, expected a floorproof.manifest.v1 manifest"],
    );
}

// ---- The request envelope ------------------------------------------------------------

#[test]
fn input_that_is_not_json() {
    let valid = request_json(&sample_manifest(), &sample_manifest());
    let truncated = &valid[..valid.len() / 2];
    let trailing = format!("{valid} x");
    // A syntax error deep inside a manifest is still a JSON error, not a manifest one.
    let unquoted = valid.replacen(r##""#e63946""##, "#e63946", 1);
    for input in [
        "",
        "   ",
        "garbage",
        "{",
        truncated,
        trailing.as_str(),
        unquoted.as_str(),
    ] {
        assert_rejected(
            compare_json(input.as_bytes()),
            ErrorCode::InvalidJson,
            &["input is not valid JSON"],
        );
    }
}

#[test]
fn input_that_is_not_utf8() {
    assert_rejected(
        compare_json(b"{\"planned\": \"\xff\"}"),
        ErrorCode::InvalidJson,
        &["not valid UTF-8", "offset 13"],
    );
}

#[test]
fn malformed_request_envelopes() {
    let manifest = serde_json::to_value(sample_manifest()).expect("a manifest serializes");
    let cases = [
        (
            json!([manifest, manifest]),
            r#"expected an object with "planned" and "observed" manifests"#,
        ),
        (json!({"planned": manifest}), "missing field `observed`"),
        (
            json!({"planned": manifest, "observed": manifest, "title": "Reset"}),
            "unknown field `title`",
        ),
        (json!("planned"), "invalid type: string"),
    ];
    for (request, message) in cases {
        assert_rejected(
            compare_value(&request),
            ErrorCode::InvalidJson,
            &["invalid request", message],
        );
    }
}

#[test]
fn a_byte_order_mark_is_ignored() {
    let request = format!(
        "\u{feff}{}",
        request_json(&sample_manifest(), &sample_manifest())
    );
    compare_json(request.as_bytes()).expect("a leading BOM is allowed");
}

#[test]
fn input_size_limit() {
    let mut request = request_json(&sample_manifest(), &sample_manifest()).into_bytes();
    request.resize(MAX_INPUT_BYTES, b' ');
    compare_json(&request).expect("exactly 16 MiB is allowed");
    request.push(b' ');
    assert_rejected(
        compare_json(&request),
        ErrorCode::TooLarge,
        &["larger than 16 MiB"],
    );
}

// ---- Messages ------------------------------------------------------------------------

#[test]
fn long_values_are_shortened_in_messages() {
    let mut planned = sample_manifest();
    planned.schema = "x".repeat(10_000);
    let err = compare(&planned, &sample_manifest()).expect_err("the schema is wrong");
    assert!(
        err.message().len() < 200,
        "message too long: {}",
        err.message()
    );
    assert!(err.message().ends_with("...)"), "{}", err.message());
}

#[test]
fn the_planned_manifest_is_checked_first() {
    let mut planned = sample_manifest();
    planned.items[2].color = "red".to_owned();
    let mut observed = sample_manifest();
    observed.items.push(item("RACK-01", 9.0, 9.0));
    assert_rejected(
        compare_both(&planned, &observed),
        ErrorCode::InvalidManifest,
        &["planned manifest", "`color`"],
    );
}

#[test]
fn errors_serialize_as_code_and_message() {
    let err = compare_json(b"[]").expect_err("not a request");
    let json = serde_json::to_value(&err).unwrap();
    assert_eq!(json["code"], "invalid_json");
    assert_eq!(json["message"], err.message());
    assert_eq!(json.as_object().map(|o| o.len()), Some(2));
}
