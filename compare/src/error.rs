//! Errors caused by the comparator's input.

use std::fmt;

use serde::Serialize;

use crate::manifest::Side;

/// Why an input was rejected. Serialized in snake case, e.g. `"duplicate_id"`.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum ErrorCode {
    /// The input is not UTF-8 JSON, or not an object holding exactly `planned` and
    /// `observed`.
    InvalidJson,
    /// A manifest breaks the `floorproof.manifest.v1` schema or one of its limits.
    InvalidManifest,
    /// A fixture id occurs more than once within one manifest.
    DuplicateId,
    /// The two manifests name different coordinate frames.
    FrameMismatch,
    /// The input is larger than [`MAX_INPUT_BYTES`](crate::limits::MAX_INPUT_BYTES).
    TooLarge,
}

impl ErrorCode {
    /// The code as it appears in JSON.
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::InvalidJson => "invalid_json",
            Self::InvalidManifest => "invalid_manifest",
            Self::DuplicateId => "duplicate_id",
            Self::FrameMismatch => "frame_mismatch",
            Self::TooLarge => "too_large",
        }
    }
}

impl fmt::Display for ErrorCode {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.as_str())
    }
}

/// An input the comparator rejects: a stable [`ErrorCode`] for programs and a sentence
/// for people.
///
/// Serializes as `{"code": "...", "message": "..."}`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct CompareError {
    code: ErrorCode,
    message: String,
}

impl CompareError {
    /// Creates an error with the given code and message.
    pub fn new(code: ErrorCode, message: impl Into<String>) -> Self {
        Self {
            code,
            message: message.into(),
        }
    }

    /// An [`ErrorCode::InvalidManifest`] error; the message starts with the manifest's
    /// name, followed by `detail`.
    pub(crate) fn invalid_manifest(side: Side, detail: impl fmt::Display) -> Self {
        Self::new(
            ErrorCode::InvalidManifest,
            format!("{side} manifest: {detail}"),
        )
    }

    /// The machine-readable code.
    pub fn code(&self) -> ErrorCode {
        self.code
    }

    /// The human-readable message. It names the manifest and the offending item or field.
    pub fn message(&self) -> &str {
        &self.message
    }
}

impl fmt::Display for CompareError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.message)
    }
}

impl std::error::Error for CompareError {}

/// Quotes a string taken from the input for use in a message: control characters are
/// escaped and long values are cut short, so a hostile value cannot flood the message.
pub(crate) fn quote(value: &str) -> String {
    const MAX_CHARS: usize = 40;
    match value.char_indices().nth(MAX_CHARS) {
        None => format!("{value:?}"),
        Some((cut, _)) => format!("{:?}...", &value[..cut]),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn codes_serialize_in_snake_case() {
        for code in [
            ErrorCode::InvalidJson,
            ErrorCode::InvalidManifest,
            ErrorCode::DuplicateId,
            ErrorCode::FrameMismatch,
            ErrorCode::TooLarge,
        ] {
            let json = serde_json::to_string(&code).unwrap();
            assert_eq!(json, format!("\"{}\"", code.as_str()));
        }
    }

    #[test]
    fn quote_escapes_control_characters() {
        assert_eq!(quote("PED-01"), r#""PED-01""#);
        assert_eq!(quote("A\u{0}B\n"), r#""A\0B\n""#);
        assert_eq!(quote("say \"hi\""), r#""say \"hi\"""#);
    }

    #[test]
    fn quote_shortens_long_values() {
        let quoted = quote(&"é".repeat(1_000));
        assert_eq!(quoted, format!("\"{}\"...", "é".repeat(40)));
    }
}
