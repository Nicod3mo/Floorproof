//! Size and range limits of the comparator input and the `floorproof.manifest.v1` format.
//!
//! Lengths are counted in characters (Unicode scalar values), not bytes. Ranges are
//! inclusive at the maximum, so a 50 m dimension or an x of 10 000 m is allowed.

/// Largest request the comparator reads, in bytes (16 MiB).
pub const MAX_INPUT_BYTES: usize = 16 * 1024 * 1024;

/// Most items one manifest may hold.
pub const MAX_ITEMS: usize = 5_000;

/// Longest fixture `id`, in characters.
pub const MAX_ID_CHARS: usize = 64;

/// Longest fixture `type`, in characters.
pub const MAX_TYPE_CHARS: usize = 32;

/// Longest `frame`, in characters.
pub const MAX_FRAME_CHARS: usize = 128;

/// Longest `label`, in characters.
pub const MAX_LABEL_CHARS: usize = 200;

/// Longest `source`, in characters.
pub const MAX_SOURCE_CHARS: usize = 64;

/// Largest fixture width, depth or height, in metres.
pub const MAX_DIMENSION_M: f64 = 50.0;

/// Largest room width, depth or height, in metres.
pub const MAX_ROOM_M: f64 = 200.0;

/// Largest absolute `x` or `z` of a position, in metres.
pub const MAX_HORIZONTAL_M: f64 = 10_000.0;

/// Largest absolute `y` of a position, in metres.
pub const MAX_VERTICAL_M: f64 = 1_000.0;
