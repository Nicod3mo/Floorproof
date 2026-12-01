//! `floorproof-compare` reads `{"planned": <manifest>, "observed": <manifest>}` on
//! standard input and prints exactly one line of JSON on standard output.
//!
//! * Exit 0: `{"ok": true, "frame": ..., "threshold_m": 0.25, "counts": {...}, "findings": [...]}`
//! * Exit 2: the input was rejected: `{"ok": false, "error": {"code": "...", "message": "..."}}`
//! * Exit 1: unexpected failure; the details are on standard error.
//!
//! At most 16 MiB of input is read; anything longer is rejected as `too_large`.

use std::io::{self, Read, Write};
use std::process::ExitCode;

use floorproof_compare::limits::MAX_INPUT_BYTES;
use floorproof_compare::{CompareError, Report, compare_json};
use serde::Serialize;

const USAGE: &str = "usage: floorproof-compare [--version] < request.json";

/// Exit status for input the comparator rejects.
const EXIT_REJECTED: u8 = 2;

#[derive(Serialize)]
struct Success<'a> {
    ok: bool,
    #[serde(flatten)]
    report: &'a Report,
}

#[derive(Serialize)]
struct Failure<'a> {
    ok: bool,
    error: &'a CompareError,
}

fn main() -> ExitCode {
    // A panic is a bug, not bad input. Report it as an internal failure (exit 1) rather
    // than with Rust's default status 101, so callers only ever see 0, 1 or 2. The panic
    // hook has already printed the details on standard error.
    std::panic::catch_unwind(run).unwrap_or(ExitCode::FAILURE)
}

fn run() -> ExitCode {
    let args: Vec<_> = std::env::args_os().skip(1).collect();
    match args.as_slice() {
        [] => compare_stdin(),
        [flag] if flag == "--version" || flag == "-V" => {
            println!("floorproof-compare {}", env!("CARGO_PKG_VERSION"));
            ExitCode::SUCCESS
        }
        [flag] if flag == "--help" || flag == "-h" => {
            println!("{USAGE}");
            ExitCode::SUCCESS
        }
        _ => {
            eprintln!("floorproof-compare: unexpected arguments\n{USAGE}");
            ExitCode::FAILURE
        }
    }
}

fn compare_stdin() -> ExitCode {
    let input = match read_stdin() {
        Ok(input) => input,
        Err(err) => {
            eprintln!("floorproof-compare: cannot read standard input: {err}");
            return ExitCode::FAILURE;
        }
    };
    let (json, status) = match compare_json(&input) {
        Ok(report) => (
            serde_json::to_string(&Success {
                ok: true,
                report: &report,
            }),
            ExitCode::SUCCESS,
        ),
        Err(error) => (
            serde_json::to_string(&Failure {
                ok: false,
                error: &error,
            }),
            ExitCode::from(EXIT_REJECTED),
        ),
    };
    let written = json.map_err(io::Error::from).and_then(|json| {
        let mut stdout = io::stdout().lock();
        writeln!(stdout, "{json}")?;
        stdout.flush()
    });
    match written {
        Ok(()) => status,
        Err(err) => {
            eprintln!("floorproof-compare: cannot write the result: {err}");
            ExitCode::FAILURE
        }
    }
}

/// Reads standard input, stopping one byte past the limit: enough for `compare_json` to
/// reject an oversized request as `too_large` without buffering all of it.
fn read_stdin() -> io::Result<Vec<u8>> {
    let mut input = Vec::new();
    io::stdin()
        .lock()
        .take(MAX_INPUT_BYTES as u64 + 1)
        .read_to_end(&mut input)?;
    Ok(input)
}
