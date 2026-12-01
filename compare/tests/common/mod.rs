//! Helpers shared by the integration tests.

// Every test file compiles this module separately and uses only some of the helpers.
#![allow(dead_code)]

use std::path::PathBuf;

use floorproof_compare::{
    CompareError, Dimensions, ErrorCode, Finding, Item, Manifest, Position, Report, Request,
    SCHEMA, compare, compare_json,
};
use serde_json::Value;

/// The frame of the hand-built manifests.
pub const FRAME: &str = "test-boutique";

/// Raw text of a demo manifest from `server/demo`.
pub fn demo_text(name: &str) -> String {
    let path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("..")
        .join("server")
        .join("demo")
        .join(name);
    std::fs::read_to_string(&path)
        .unwrap_or_else(|err| panic!("cannot read {}: {err}", path.display()))
}

/// The demo request: both demo files, verbatim, in one object.
pub fn demo_request() -> String {
    format!(
        "{{\"planned\": {}, \"observed\": {}}}",
        demo_text("planned.json"),
        demo_text("observed.json")
    )
}

/// A one-metre table at (x, 0, z).
pub fn item(id: &str, x: f64, z: f64) -> Item {
    Item {
        id: id.to_owned(),
        fixture_type: "table".to_owned(),
        dimensions: Dimensions {
            width: 1.0,
            depth: 1.0,
            height: 1.0,
        },
        position: Position { x, y: 0.0, z },
        color: "#d4a373".to_owned(),
    }
}

/// A manifest in [`FRAME`] holding `items`, without the optional fields.
pub fn manifest(items: Vec<Item>) -> Manifest {
    Manifest {
        schema: SCHEMA.to_owned(),
        frame: FRAME.to_owned(),
        label: String::new(),
        source: String::new(),
        room: None,
        items,
    }
}

/// A valid three-fixture manifest: TABLE-01, RACK-01 and PED-01, in that order.
pub fn sample_manifest() -> Manifest {
    let mut rack = item("RACK-01", 3.0, 1.0);
    rack.fixture_type = "rack".to_owned();
    rack.color = "#9aa5b1".to_owned();
    let mut pedestal = item("PED-01", 5.0, 2.0);
    pedestal.fixture_type = "pedestal".to_owned();
    pedestal.color = "#e63946".to_owned();
    manifest(vec![item("TABLE-01", 1.0, 1.0), rack, pedestal])
}

/// The request the binary reads, as JSON text.
pub fn request_json(planned: &Manifest, observed: &Manifest) -> String {
    serde_json::to_string(&Request {
        planned: planned.clone(),
        observed: observed.clone(),
    })
    .expect("a request serializes")
}

/// A valid request (the sample manifest twice) as a JSON value, ready to be broken.
pub fn sample_request() -> Value {
    serde_json::from_str(&request_json(&sample_manifest(), &sample_manifest()))
        .expect("the sample request is JSON")
}

/// Compares through both entry points, the JSON request and the typed API, and checks
/// that they agree before returning the result.
pub fn compare_both(planned: &Manifest, observed: &Manifest) -> Result<Report, CompareError> {
    let typed = compare(planned, observed);
    let json = compare_json(request_json(planned, observed).as_bytes());
    assert_eq!(typed, json, "the typed API and the JSON request disagree");
    json
}

/// Compares a JSON request value.
pub fn compare_value(request: &Value) -> Result<Report, CompareError> {
    compare_json(request.to_string().as_bytes())
}

/// Asserts that `result` is an error with `code` whose message mentions every fragment.
#[track_caller]
pub fn assert_rejected(result: Result<Report, CompareError>, code: ErrorCode, fragments: &[&str]) {
    let err = match result {
        Ok(report) => panic!(
            "expected {code}, got a report with {:?}",
            finding_ids(&report)
        ),
        Err(err) => err,
    };
    assert_eq!(
        err.code(),
        code,
        "unexpected code; message: {}",
        err.message()
    );
    for fragment in fragments {
        assert!(
            err.message().contains(fragment),
            "message {:?} does not mention {fragment:?}",
            err.message()
        );
    }
}

/// The ids of a report's findings, in report order.
pub fn finding_ids(report: &Report) -> Vec<&str> {
    report.findings.iter().map(|f| f.id.as_str()).collect()
}

/// The finding with the given id.
#[track_caller]
pub fn finding<'a>(report: &'a Report, id: &str) -> &'a Finding {
    report
        .findings
        .iter()
        .find(|f| f.id == id)
        .unwrap_or_else(|| panic!("no finding {id} among {:?}", finding_ids(report)))
}
