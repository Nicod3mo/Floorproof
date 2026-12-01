//! The `floorproof-compare` binary: a request on stdin, exactly one JSON line on stdout,
//! and exit status 0 (report), 2 (rejected input) or 1 (unexpected failure).

mod common;

use std::io::Write;
use std::process::{Command, Output, Stdio};

use common::{demo_request, item, request_json, sample_manifest};
use floorproof_compare::limits::MAX_INPUT_BYTES;
use serde_json::{Value, json};

/// Runs the binary with `args`, feeding it `stdin`.
fn run(args: &[&str], stdin: Vec<u8>) -> Output {
    let mut child = Command::new(env!("CARGO_BIN_EXE_floorproof-compare"))
        .args(args)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .expect("the binary starts");
    let mut pipe = child.stdin.take().expect("stdin is piped");
    // Feed stdin from another thread while this one collects the output, so that neither
    // side can block on a full pipe. The binary stops reading oversized input early, so
    // a failed write (a broken pipe) is expected there and ignored.
    let writer = std::thread::spawn(move || {
        let _ = pipe.write_all(&stdin);
    });
    let output = child.wait_with_output().expect("the binary finishes");
    writer.join().expect("the stdin writer finishes");
    output
}

/// The single JSON line on stdout.
#[track_caller]
fn stdout_json(output: &Output) -> Value {
    let stdout = std::str::from_utf8(&output.stdout).expect("stdout is UTF-8");
    assert!(
        stdout.ends_with('\n') && stdout.matches('\n').count() == 1,
        "stdout is not exactly one line: {stdout:?}"
    );
    serde_json::from_str(stdout).expect("stdout is JSON")
}

/// The keys of a JSON object, sorted.
fn keys(value: &Value) -> Vec<&str> {
    let mut keys: Vec<&str> = value
        .as_object()
        .expect("a JSON object")
        .keys()
        .map(String::as_str)
        .collect();
    keys.sort_unstable();
    keys
}

/// Asserts a rejection: exit 2 and `{"ok": false, "error": {"code": code, "message": ...}}`.
#[track_caller]
fn assert_rejected(output: &Output, code: &str) -> String {
    assert_eq!(
        output.status.code(),
        Some(2),
        "stderr: {}",
        String::from_utf8_lossy(&output.stderr)
    );
    let json = stdout_json(output);
    assert_eq!(keys(&json), ["error", "ok"]);
    assert_eq!(json["ok"], false);
    assert_eq!(keys(&json["error"]), ["code", "message"]);
    assert_eq!(json["error"]["code"], code);
    let message = json["error"]["message"]
        .as_str()
        .expect("the message is a string");
    assert!(!message.is_empty());
    message.to_owned()
}

#[test]
fn demo_pair_prints_the_report_and_exits_0() {
    let output = run(&[], demo_request().into_bytes());
    assert_eq!(
        output.status.code(),
        Some(0),
        "stderr: {}",
        String::from_utf8_lossy(&output.stderr)
    );
    let report = stdout_json(&output);

    assert_eq!(
        keys(&report),
        ["counts", "findings", "frame", "ok", "threshold_m"]
    );
    assert_eq!(report["ok"], true);
    assert_eq!(report["frame"], "floorproof-demo-boutique");
    assert_eq!(report["threshold_m"], 0.25);
    assert_eq!(
        report["counts"],
        json!({"planned": 14, "observed": 14, "missing": 1, "added": 1, "moved": 1, "unchanged": 12})
    );

    let findings = report["findings"].as_array().expect("findings is an array");
    let ids: Vec<&str> = findings.iter().map(|f| f["id"].as_str().unwrap()).collect();
    assert_eq!(ids, ["missing:RACK-02", "added:TABLE-02", "moved:PED-01"]);
    for finding in findings {
        assert_eq!(
            keys(finding),
            [
                "displacement_m",
                "dx_m",
                "dz_m",
                "fixture_id",
                "id",
                "kind",
                "observed",
                "planned",
                "type"
            ]
        );
    }

    let [rack, table, pedestal] = findings.as_slice() else {
        panic!("expected three findings");
    };
    assert_eq!(
        (&rack["kind"], &rack["fixture_id"], &rack["type"]),
        (&json!("missing"), &json!("RACK-02"), &json!("rack"))
    );
    assert_eq!(rack["observed"], Value::Null);
    assert_eq!(rack["displacement_m"], Value::Null);
    assert_eq!(
        rack["planned"]["position"],
        json!({"x": 2.4, "y": 0.0, "z": 4.8})
    );

    assert_eq!(
        (&table["kind"], &table["type"]),
        (&json!("added"), &json!("table"))
    );
    assert_eq!(table["planned"], Value::Null);
    assert_eq!(
        (&table["dx_m"], &table["dz_m"]),
        (&Value::Null, &Value::Null)
    );

    assert_eq!(pedestal["kind"], "moved");
    assert_eq!(pedestal["displacement_m"], 1.2);
    assert_eq!(pedestal["dx_m"], 0.72);
    assert_eq!(pedestal["dz_m"], 0.96);
    // Items are echoed with the manifest's own field names.
    let planned = &pedestal["planned"];
    assert_eq!(
        keys(planned),
        ["color", "dimensions", "id", "position", "type"]
    );
    assert_eq!(
        planned["dimensions"],
        json!({"width": 0.8, "depth": 0.8, "height": 0.9})
    );
    assert_eq!(planned["position"], json!({"x": 6.4, "y": 0.0, "z": 5.4}));
    assert_eq!(
        pedestal["observed"]["position"],
        json!({"x": 7.12, "y": 0.0, "z": 6.36})
    );
    assert_eq!(planned["color"], "#e63946");
}

#[test]
fn report_fields_come_in_contract_order() {
    let output = run(&[], demo_request().into_bytes());
    let stdout = String::from_utf8(output.stdout).expect("stdout is UTF-8");
    let expected_start = concat!(
        r#"{"ok":true,"frame":"floorproof-demo-boutique","threshold_m":0.25,"#,
        r#""counts":{"planned":14,"observed":14,"missing":1,"added":1,"moved":1,"unchanged":12},"#,
        r#""findings":[{"id":"missing:RACK-02","kind":"missing","fixture_id":"RACK-02","type":"rack","#,
        r#""planned":{"id":"RACK-02","type":"rack","dimensions":{"width":1.5,"depth":0.55,"height":1.6},"#,
        r##""position":{"x":2.4,"y":0.0,"z":4.8},"color":"#9aa5b1"},"##,
        r#""observed":null,"displacement_m":null,"dx_m":null,"dz_m":null}"#,
    );
    assert!(stdout.starts_with(expected_start), "stdout: {stdout}");
}

#[test]
fn duplicate_ids_exit_2_with_duplicate_id() {
    let mut planned = sample_manifest();
    planned.items.push(item("RACK-01", 9.0, 9.0));
    let output = run(&[], request_json(&planned, &sample_manifest()).into_bytes());
    let message = assert_rejected(&output, "duplicate_id");
    assert!(message.contains("planned manifest"), "{message}");
    assert!(message.contains(r#""RACK-01""#), "{message}");
}

#[test]
fn mismatched_frames_exit_2_with_frame_mismatch() {
    let mut observed = sample_manifest();
    observed.frame = "another-store".to_owned();
    let output = run(
        &[],
        request_json(&sample_manifest(), &observed).into_bytes(),
    );
    let message = assert_rejected(&output, "frame_mismatch");
    assert!(message.contains(r#""another-store""#), "{message}");
}

#[test]
fn invalid_manifests_exit_2_with_invalid_manifest() {
    let mut observed = sample_manifest();
    observed.items[2].color = "red".to_owned();
    let output = run(
        &[],
        request_json(&sample_manifest(), &observed).into_bytes(),
    );
    let message = assert_rejected(&output, "invalid_manifest");
    assert!(
        message.contains(r#"observed manifest: item "PED-01""#),
        "{message}"
    );
}

#[test]
fn garbage_exits_2_with_invalid_json() {
    assert_rejected(&run(&[], b"this is not json".to_vec()), "invalid_json");
    assert_rejected(&run(&[], Vec::new()), "invalid_json");
}

#[test]
fn oversized_input_exits_2_with_too_large() {
    let output = run(&[], vec![b' '; MAX_INPUT_BYTES + 1]);
    let message = assert_rejected(&output, "too_large");
    assert!(message.contains("16 MiB"), "{message}");
}

#[test]
fn input_of_exactly_the_limit_is_read() {
    let mut request = demo_request().into_bytes();
    request.resize(MAX_INPUT_BYTES, b' ');
    let output = run(&[], request);
    assert_eq!(output.status.code(), Some(0));
    assert_eq!(stdout_json(&output)["ok"], true);
}

#[test]
fn version_flag_prints_the_crate_version() {
    let output = run(&["--version"], Vec::new());
    assert_eq!(output.status.code(), Some(0));
    assert_eq!(
        String::from_utf8(output.stdout).unwrap(),
        format!("floorproof-compare {}\n", env!("CARGO_PKG_VERSION"))
    );
}

#[test]
fn unknown_arguments_exit_1_with_usage_on_stderr() {
    let output = run(&["--frobnicate"], Vec::new());
    assert_eq!(output.status.code(), Some(1));
    assert!(output.stdout.is_empty());
    let stderr = String::from_utf8(output.stderr).unwrap();
    assert!(
        stderr.contains("usage: floorproof-compare"),
        "stderr: {stderr}"
    );
}
